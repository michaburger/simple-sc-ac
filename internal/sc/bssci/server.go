// Package bssci is the base station side of simple-sc: it accepts TLS connections from
// base stations, negotiates the BSSCI version, checks the base station, and handles
// attach, detach, uplinks and downlinks. Message definitions come from the loaded schema
// files, the version of each session selects the schema.
package bssci

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/michaburger/simple-sc-ac/internal/common/idt"
	"github.com/michaburger/simple-sc-ac/internal/common/labca"
	"github.com/michaburger/simple-sc-ac/internal/proto/codec"
	"github.com/michaburger/simple-sc-ac/internal/proto/engine"
	"github.com/michaburger/simple-sc-ac/internal/proto/framing"
	"github.com/michaburger/simple-sc-ac/internal/proto/schema"
	"github.com/michaburger/simple-sc-ac/internal/proto/session"
	"github.com/michaburger/simple-sc-ac/internal/proto/trace"
	"github.com/michaburger/simple-sc-ac/internal/proto/version"
	"github.com/michaburger/simple-sc-ac/internal/sc/registry"
)

// Interface name of BSSCI in the schema files.
const Interface = "bssci"

// Events lets another part of simple-sc (the SCACI side) follow what happens on BSSCI.
type Events interface {
	Uplink(u registry.Uplink)
	Attached(ep registry.EndPoint, a AttachInfo)
	Detached(epEui string, d DetachInfo)
	DownlinkResult(d registry.Downlink)
	// DownlinkRx passes dlRxAck, dlRxStat and dlRxStcs of a base station on.
	DownlinkRx(command, bsEui string, ep registry.EndPoint, msg map[string]any)
}

// AttachInfo describes an accepted over-the-air attach.
type AttachInfo struct {
	BSEui     string
	AttachCnt int64
	Nonce     []byte
	Sign      []byte
	ShAddr    int
	Reception registry.Reception
}

// DetachInfo describes a detach.
type DetachInfo struct {
	BSEui     string
	AttachCnt int64
	PacketCnt int64
	Sign      []byte
	Reception registry.Reception
}

// Config of the server.
type Config struct {
	Events          Events // optional
	SCEui           idt.EUI64
	Schemas         *schema.Set
	Registry        *registry.Registry
	Log             *slog.Logger
	Trace           trace.Sink
	TLS             *tls.Config // server certificate, client CA pool, RequireAndVerifyClientCert
	Policy          version.Policy
	Mode            engine.Mode
	Unknown         string // reject, pending, accept
	ResponseTimeout time.Duration
	IdlePing        time.Duration
	StatusInterval  time.Duration
	DedupWindow     time.Duration
	// SessionRetention is how long the state of a lost session is kept for a resume,
	// default 48 hours. A negative value turns resume off.
	SessionRetention time.Duration
	// RefusalHold is how long simple-sc remembers that a base station refused the version
	// offered by policy offer-highest, default 24 hours. Within it, the base station gets
	// the version it asks for.
	RefusalHold time.Duration
	Name        string
	SwVersion   string
}

// Server accepts base stations.
type Server struct {
	cfg      Config
	versions []version.Version
	mem      *version.Memory
	dedup    *dedup
	quality  *quality

	mu         sync.Mutex
	sessions   map[string]*Session // by bsEui text
	attaches   map[string]attachClaim
	detaches   map[string]attachClaim
	replayWarn map[string]time.Time // last WARN of a replay drop per end-point
	retained   session.Retained

	droppedUnknown atomic.Int64
}

type attachClaim struct {
	bs    string
	cnt   int64
	until time.Time
}

// New checks the configuration. At least one BSSCI schema file has to be loaded.
func New(cfg Config) (*Server, error) {
	var vs []version.Version
	for _, v := range cfg.Schemas.Versions(Interface) {
		pv, err := version.Parse(v)
		if err != nil {
			return nil, err
		}
		vs = append(vs, pv)
	}
	if len(vs) == 0 {
		return nil, errors.New("bssci: no BSSCI schema files loaded")
	}
	if cfg.Trace == nil {
		cfg.Trace = trace.Discard
	}
	if cfg.ResponseTimeout == 0 {
		cfg.ResponseTimeout = 5 * time.Second
	}
	if cfg.DedupWindow == 0 {
		cfg.DedupWindow = 500 * time.Millisecond
	}
	if cfg.SessionRetention == 0 {
		cfg.SessionRetention = 48 * time.Hour
	}
	if cfg.RefusalHold == 0 {
		cfg.RefusalHold = 24 * time.Hour
	}
	s := &Server{cfg: cfg, versions: vs, mem: version.NewMemoryHold(cfg.RefusalHold), quality: newQuality(), sessions: map[string]*Session{}, attaches: map[string]attachClaim{},
		detaches: map[string]attachClaim{}, replayWarn: map[string]time.Time{}}
	s.retained.Retention = cfg.SessionRetention
	cfg.Registry.RetainedSessions(Interface).Attach(&s.retained, cfg.Log)
	s.dedup = newDedup(cfg.DedupWindow, s.storeUplink)
	return s, nil
}

// Serve accepts connections on ln until ctx ends. It returns after every session has
// ended, so that the retained sessions are written before the registry is closed.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	go func() { <-ctx.Done(); ln.Close() }()
	_ = s.cfg.Registry.ResetConnections()
	var wg sync.WaitGroup
	defer func() {
		wg.Wait()
		s.dedup.flushAll() // no session left: store what waits in the deduplication window
	}()
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		wg.Add(1)
		go func() { defer wg.Done(); s.handle(ctx, c) }()
	}
}

// Session is one connected base station.
type Session struct {
	srv     *Server
	BSEui   string
	Version string
	enabled atomic.Bool // false while the base station is pending
	Class   string
	Bidi    bool
	// Vendor, model and software version as the base station sent them in con.
	Vendor, Model, SwVersion string
	eng                      *engine.Engine
	sch                      *schema.Schema
	ready                    chan struct{} // closed after conCmp
	once                     sync.Once
	mu                       sync.Mutex
	pending                  map[int64]pendingAttach // attach opId -> data, committed on attCmp
	pendingDet               map[int64]pendingDetach // detach opId -> data, committed on detCmp
	log                      *slog.Logger

	bsUuid, scUuid []byte
	resume         *session.State // the previous session, when this one resumes it
	ended          bool           // the base station disconnected without snRetain

	requested version.Version // version in con
	conFailed error           // the base station answered conRsp with an error
}

type pendingAttach struct {
	ep        registry.EndPoint
	attachCnt int64
	snKey     string
	shAddr    int
	nonce     []byte
	sign      []byte
	rec       registry.Reception
}

// replay is a connection whose first frame was already read: it serves those bytes first.
type replay struct {
	net.Conn
	r io.Reader
}

func (c *replay) Read(p []byte) (int, error) { return c.r.Read(p) }

func (s *Server) handle(ctx context.Context, raw net.Conn) {
	log := s.cfg.Log.With("peer", raw.RemoteAddr().String())
	defer raw.Close()
	conn := raw
	var fingerprint string
	if tc, ok := raw.(*tls.Conn); ok {
		_ = tc.SetDeadline(time.Now().Add(10 * time.Second))
		if err := tc.Handshake(); err != nil {
			if errors.Is(err, io.EOF) { // TCP health checks and port scans
				log.Debug("connection closed before the TLS handshake")
			} else {
				log.Warn("TLS handshake failed", "err", err)
			}
			return
		}
		_ = tc.SetDeadline(time.Time{})
		if pc := tc.ConnectionState().PeerCertificates; len(pc) > 0 {
			fingerprint = labca.Fingerprint(pc[0])
		}
	}
	any1, _ := s.cfg.Schemas.Get(Interface, s.versions[len(s.versions)-1].String())
	id, _ := framing.ParseIdentifier(any1.Identifier)
	fr := framing.NewReader(conn, id)
	_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
	first, err := fr.ReadFrame()
	_ = conn.SetReadDeadline(time.Time{})
	if err != nil {
		log.Warn("no connect message", "err", err)
		return
	}
	con, err := codec.DecodeMap(first)
	if err != nil || con["command"] != "con" {
		log.Warn("first message is not con", "err", err)
		return
	}
	reqStr, _ := con["version"].(string)
	bsEuiN, _ := schema.AsUint64(con["bsEui"])
	bsEui := idt.EUI64(bsEuiN).String()
	log = log.With("bsEui", bsEui, "requested", reqStr)
	req, perr := version.Parse(reqStr)
	var chosen version.Version
	if perr == nil {
		chosen, perr = version.Accept(s.cfg.Policy, req, s.versions, bsEui, s.mem)
		if top := s.versions[len(s.versions)-1]; perr == nil && s.cfg.Policy == version.OfferHighest && !chosen.Compatible(top) && s.mem.HasRefused(bsEui, top) {
			log.Debug("base station refused a higher version before, answering with the requested one", "answered", chosen.String())
		}
	}
	sessSchema := any1
	if perr == nil {
		sessSchema, _ = s.cfg.Schemas.Get(Interface, chosen.String())
	}
	header, _ := framing.Header(id, len(first))
	rc := &replay{Conn: conn, r: io.MultiReader(bytes.NewReader(append(header, first...)), conn)}

	sess := &Session{srv: s, BSEui: bsEui, Version: sessSchema.Version, sch: sessSchema, ready: make(chan struct{}),
		pending: map[int64]pendingAttach{}, log: log.With("version", sessSchema.Version), requested: req}
	// The decision about the connect is taken before the engine starts, the handler only
	// answers it.
	conErr := s.checkConnect(sess, con, fingerprint, perr)
	sess.bsUuid, _ = schema.AsBytes(con["snBsUuid"])
	sess.scUuid = session.NewUUID()
	if conErr == nil {
		if st, ok := s.retained.Take(bsEui, session.Request{PeerUUID: sess.bsUuid, Version: sess.Version,
			PeerOpID: optInt(con["snBsOpId"]), KnownOwnOpID: optInt(con["snScOpId"])}); ok {
			sess.resume, sess.scUuid = &st, st.OwnUUID
		}
		sess.Bidi, _ = con["bidi"].(bool)
		sess.Vendor, _ = con["vendor"].(string)
		sess.Model, _ = con["model"].(string)
		sess.SwVersion, _ = con["swVersion"].(string)
		sess.Class, _ = con["bsClass"].(string)
		if sess.Class == "" { // BSSCI 1.0 has no class
			sess.Class = "z"
			if sess.Bidi {
				sess.Class = "a"
			}
		}
	}
	eng, err := engine.New(engine.Config{
		Schema: sessSchema, Side: engine.Acceptor, Mode: s.cfg.Mode, Trace: s.cfg.Trace, ConnName: "bssci/" + bsEui,
		ResponseTimeout: s.cfg.ResponseTimeout, IdlePing: s.cfg.IdlePing,
		Handler: func(ctx context.Context, op *schema.Operation, msg map[string]any) (map[string]any, *engine.OpError) {
			return sess.handle(ctx, op, msg, conErr)
		},
		Complete: sess.complete,
	})
	if err != nil {
		log.Error("engine", "err", err)
		return
	}
	sess.eng = eng
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	go func() {
		select {
		case <-sess.ready:
			s.established(runCtx, sess)
		case <-done:
		}
	}()
	err = eng.Run(runCtx, rc)
	close(done)
	s.drop(sess)
	if conErr == nil && perr == nil && ctx.Err() == nil && !sess.isReady() {
		s.connectFailed(sess, chosen)
	}
	switch {
	case conErr != nil:
	case err != nil:
		log.Info("base station disconnected", "err", err)
	default: // a clean close has no error to report
		log.Info("base station disconnected")
	}
}

// connectFailed runs when a base station ended the connect after conRsp, with an error
// or by closing the connection. If simple-sc offered a higher version than requested
// (offer-highest), the refusal is remembered for RefusalHold: the next con of the base
// station within that time gets the requested version, as with policy follow. Some base
// stations refuse an offered version and reconnect at once with the same request, without
// this they loop.
func (s *Server) connectFailed(sess *Session, offered version.Version) {
	if s.cfg.Policy != version.OfferHighest || offered.Compatible(sess.requested) {
		return
	}
	fallback, err := version.Accept(version.Follow, sess.requested, s.versions, "", nil)
	if err != nil || fallback.Compatible(offered) {
		return // nothing else to offer
	}
	first := !s.mem.HasRefused(sess.BSEui, offered)
	s.mem.Refused(sess.BSEui, offered)
	if !first {
		return
	}
	attrs := []any{"hold", s.cfg.RefusalHold.String()}
	sess.mu.Lock()
	cerr := sess.conFailed
	sess.mu.Unlock()
	if cerr != nil {
		attrs = append(attrs, "err", cerr)
	} else {
		attrs = append(attrs, "err", "connection closed before conCmp")
	}
	sess.log.Warn(fmt.Sprintf("base station refused offered version %s, falling back to %s", offered, fallback), attrs...)
}

func (sess *Session) isReady() bool {
	select {
	case <-sess.ready:
		return true
	default:
		return false
	}
}

// checkConnect decides whether a connect is accepted: version, certificate bound to the
// EUI, state of the base station, one session per EUI.
func (s *Server) checkConnect(sess *Session, con map[string]any, fingerprint string, verr error) *engine.OpError {
	if verr != nil {
		sess.log.Warn("connect refused: version", "err", verr)
		return engine.Errorf(engine.EPROTONOSUPPORT, "protocol version not supported")
	}
	if id, _ := schema.AsInt64(con["opId"]); id != 0 {
		return engine.Errorf(engine.EINVAL, "connect must use operation ID 0")
	}
	reg := s.cfg.Registry
	bs, err := reg.BaseStation(sess.BSEui)
	switch {
	case errors.Is(err, registry.ErrNotFound):
		switch s.cfg.Unknown {
		case "accept":
			if err := reg.AddBaseStation(sess.BSEui, "enabled", fingerprint); err != nil {
				return engine.Errorf(engine.EPERM, "registry: %v", err)
			}
			sess.enabled.Store(true)
			sess.log.Info("unknown base station accepted (lab mode)", "fingerprint", fingerprint)
		case "pending":
			if err := reg.AddBaseStation(sess.BSEui, "pending", fingerprint); err != nil {
				return engine.Errorf(engine.EPERM, "registry: %v", err)
			}
			sess.log.Warn("unknown base station connected as pending, accept it to give it end-point data", "fingerprint", fingerprint)
		default:
			sess.log.Warn("connect refused: unknown base station")
			return engine.Errorf(engine.EPERM, "base station not registered")
		}
	case err != nil:
		return engine.Errorf(engine.EPERM, "registry: %v", err)
	default:
		if bs.State == "disabled" {
			sess.log.Warn("connect refused: base station disabled")
			return engine.Errorf(engine.EPERM, "base station disabled")
		}
		if bs.Fingerprint != "" && fingerprint != "" && bs.Fingerprint != fingerprint {
			sess.log.Warn("connect refused: certificate does not match the registered base station")
			return engine.Errorf(engine.EPERM, "certificate not bound to this base station EUI")
		}
		if bs.Fingerprint == "" && fingerprint != "" {
			_ = reg.SetBaseStationState(sess.BSEui, bs.State, fingerprint)
		}
		sess.enabled.Store(bs.State == "enabled")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, busy := s.sessions[sess.BSEui]; busy {
		sess.log.Warn("connect refused: EUI already connected")
		return engine.Errorf(engine.EPERM, "base station EUI already in use")
	}
	s.sessions[sess.BSEui] = sess
	return nil
}

func (s *Server) drop(sess *Session) {
	s.mu.Lock()
	if s.sessions[sess.BSEui] == sess {
		delete(s.sessions, sess.BSEui)
		s.mu.Unlock()
		_ = s.cfg.Registry.Disconnected(sess.BSEui)
		s.retain(sess)
		return
	}
	s.mu.Unlock()
}

// retain keeps the state of a session that was up, for a resume.
func (s *Server) retain(sess *Session) {
	select {
	case <-sess.ready:
	default:
		return
	}
	if sess.ended || len(sess.bsUuid) == 0 {
		s.retained.Forget(sess.BSEui)
		return
	}
	next, last, seen := sess.eng.IDs()
	if r := sess.resume; r != nil && r.PeerSeen && (!seen || last < r.LastPeer) {
		last, seen = r.LastPeer, true // nothing new from the base station since the resume
	}
	s.retained.Keep(sess.BSEui, session.State{OwnUUID: sess.scUuid, PeerUUID: sess.bsUuid, Version: sess.Version,
		NextOwn: next, LastPeer: last, PeerSeen: seen})
}

// flushAll stores every uplink that is still in its deduplication window, at shutdown, so
// that it is not lost when the registry closes.
func (d *dedup) flushAll() {
	d.mu.Lock()
	var due []registry.Uplink
	for _, e := range d.order {
		if u, ok := d.open[e.key]; ok {
			due = append(due, *u)
			delete(d.open, e.key)
		}
	}
	d.order = nil
	d.mu.Unlock()
	for _, u := range due {
		d.flush(u)
	}
}

func optInt(v any) *int64 {
	if i, ok := schema.AsInt64(v); ok {
		return &i
	}
	return nil
}

// Sessions returns the connected base stations.
func (s *Server) Sessions() []*Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*Session, 0, len(s.sessions))
	for _, v := range s.sessions {
		out = append(out, v)
	}
	return out
}

func (sess *Session) handle(ctx context.Context, op *schema.Operation, msg map[string]any, conErr *engine.OpError) (map[string]any, *engine.OpError) {
	if op.Command == "con" {
		if conErr != nil {
			return nil, conErr
		}
		return sess.sch.Fit(op, schema.Response, map[string]any{
			"version": sess.Version, "scEui": uint64(sess.srv.cfg.SCEui), "snResume": sess.resume != nil, "snScUuid": sess.scUuid,
			"name": sess.srv.cfg.Name, "vendor": "simple-sc-ac", "model": "simple-sc", "swVersion": sess.srv.cfg.SwVersion,
		}), nil
	}
	select {
	case <-sess.ready:
	default:
		return nil, engine.Errorf(engine.EPERM, "no operation before the connect is complete")
	}
	switch op.Command {
	case "att":
		return sess.onAttach(msg)
	case "det":
		return sess.onDetach(msg)
	case "ulData":
		return sess.onUplink(msg)
	case "discon":
		retain, _ := msg["snRetain"].(bool)
		sess.ended = !retain
		return sess.sch.Fit(op, schema.Response, map[string]any{"snRetain": retain}), nil
	case "dlDataRes":
		return sess.onDownlinkResult(msg)
	case "dlRxAck", "dlRxStat", "dlRxStcs":
		return sess.onDownlinkRx(op.Command, msg)
	case "dlRxStatRes", "dlRxStcsRes":
		res, _ := msg["result"].(string)
		eui, _ := euiText(msg["epEui"])
		sess.log.Info("query result", "command", op.Command, "epEui", eui, "result", res)
		return map[string]any{}, nil
	}
	return nil, engine.Errorf(engine.EOPNOTSUPP, "%s not supported by simple-sc yet", op.Command)
}

func (sess *Session) complete(op *schema.Operation, opID int64, msg map[string]any, err error) {
	switch op.Command {
	case "con":
		if err == nil && msg != nil && msg["command"] == "conCmp" {
			if sess.resume != nil {
				if err := sess.eng.ContinueIDs(sess.resume.NextOwn); err != nil {
					sess.log.Warn("session resume", "err", err)
				}
			}
			sess.once.Do(func() { close(sess.ready) })
		} else {
			if err != nil {
				sess.mu.Lock()
				sess.conFailed = err
				sess.mu.Unlock()
			}
			sess.eng.Close()
		}
	case "att":
		sess.mu.Lock()
		pa, ok := sess.pending[opID]
		delete(sess.pending, opID)
		sess.mu.Unlock()
		switch {
		case !ok:
		case err != nil:
			sess.srv.releaseAttach(pa.ep.EUI, sess.BSEui)
		default:
			sess.srv.commitAttach(sess, pa)
		}
	case "det":
		sess.mu.Lock()
		pd, ok := sess.pendingDet[opID]
		delete(sess.pendingDet, opID)
		sess.mu.Unlock()
		switch {
		case !ok: // refused, or a repeated detach of a detached end-point
		case err != nil:
			sess.srv.releaseDetach(pd.eui, sess.BSEui)
			sess.log.Warn("detach not completed by the base station, the end-point stays attached", "epEui", pd.eui, "err", err)
		default:
			sess.srv.commitDetach(sess, pd)
		}
	case "discon":
		sess.eng.Close()
	}
}

// established runs after conCmp: registry update, state sync, status polling.
func (s *Server) established(ctx context.Context, sess *Session) {
	_ = s.cfg.Registry.Connected(registry.BaseStation{EUI: sess.BSEui, Version: sess.Version, Class: sess.Class, Bidi: sess.Bidi,
		Vendor: sess.Vendor, Model: sess.Model, SwVersion: sess.SwVersion})
	if sess.resume != nil {
		sess.log.Info("base station connected, session resumed", "state", sess.State(), "class", sess.Class)
	} else {
		sess.log.Info("base station connected", "state", sess.State(), "class", sess.Class)
		s.expireQueued(sess) // a new session: the base station dropped its downlink queue
		if sess.enabled.Load() {
			s.syncEndPoints(ctx, sess)
		}
	}
	if s.cfg.StatusInterval > 0 {
		go s.pollStatus(ctx, sess)
	}
}

// State is the registry state of the base station: enabled or pending.
func (sess *Session) State() string {
	if sess.enabled.Load() {
		return "enabled"
	}
	return "pending"
}

// Enable is called by the admin interface when a pending base station is accepted.
func (s *Server) Enable(ctx context.Context, bsEui string) {
	s.mu.Lock()
	sess := s.sessions[bsEui]
	s.mu.Unlock()
	if sess != nil {
		sess.enabled.Store(true)
		s.syncEndPoints(ctx, sess)
	}
}

// Close ends the session of a base station, e.g. after it was disabled.
func (s *Server) CloseSession(bsEui string) {
	s.mu.Lock()
	sess := s.sessions[bsEui]
	s.mu.Unlock()
	if sess != nil {
		sess.eng.Close()
	}
}

// ClientCAPool reads a CA file for the TLS configuration.
func ClientCAPool(pem []byte) (*x509.CertPool, error) {
	p := x509.NewCertPool()
	if !p.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("bssci: no certificate in CA file")
	}
	return p, nil
}
