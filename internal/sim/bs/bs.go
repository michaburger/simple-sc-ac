// Package bs is a simulated base station for tests and for the sim-bs tool. It speaks
// BSSCI through the same engine as simple-sc, from the opener side, and produces attach
// requests and uplinks of simulated end-points with real signatures.
package bs

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/michaburger/simple-sc-ac/internal/common/idt"
	"github.com/michaburger/simple-sc-ac/internal/common/mcrypto"
	"github.com/michaburger/simple-sc-ac/internal/proto/engine"
	"github.com/michaburger/simple-sc-ac/internal/proto/schema"
	"github.com/michaburger/simple-sc-ac/internal/proto/session"
	"github.com/michaburger/simple-sc-ac/internal/proto/trace"
	"github.com/michaburger/simple-sc-ac/internal/proto/version"
)

// Config of a simulated base station.
type Config struct {
	EUI     idt.EUI64
	Version string // version to request, e.g. "1.1.0"
	Bidi    bool
	Class   string // bsClass on 1.1, default "a"
	Schemas *schema.Set
	TLS     *tls.Config
	Trace   trace.Sink
	Timeout time.Duration
	// DLExpiry is how long a queued downlink waits for a window before it expires,
	// default 5 minutes.
	DLExpiry time.Duration
	// RefuseCode is the error code sent when the SC answers con with a version the
	// simulator does not speak, default EPROTONOSUPPORT (93). Some base stations send
	// EOPNOTSUPP (95).
	RefuseCode int64
	// EqSnr, when set, is sent as eqSnr in every attach, uplink and detach, whatever the
	// end-point and the snr, as some base stations do. Without it eqSnr is not sent.
	EqSnr *float64
}

// Propagated is what the SC told this base station about an end-point.
type Propagated struct {
	ShAddr   uint64
	NwkSnKey []byte
	Detached bool
}

// BS is a connected simulated base station.
type BS struct {
	cfg     Config
	addr    string
	Session string // version of the session as answered by the SC
	Resumed bool   // the last connect resumed the previous session
	eng     *engine.Engine
	conn    net.Conn
	sch     *schema.Schema
	req     version.Version
	state   session.State // UUIDs of the session, for a resume

	mu      sync.Mutex
	known   map[string]Propagated
	polls   int
	queue   map[string][]*Downlink // queued downlinks by end-point
	sent    []Downlink
	rxQuery map[string]bool // end-points with a pending dlRxStatQry
}

// Dial connects to the SC at addr and runs the connect operation.
func Dial(ctx context.Context, addr string, cfg Config) (*BS, error) {
	if cfg.Timeout == 0 {
		cfg.Timeout = 5 * time.Second
	}
	if cfg.Class == "" {
		cfg.Class = "a"
	}
	if cfg.DLExpiry == 0 {
		cfg.DLExpiry = 5 * time.Minute
	}
	req, err := version.Parse(cfg.Version)
	if err != nil {
		return nil, err
	}
	sch, ok := cfg.Schemas.Get("bssci", cfg.Version)
	if !ok { // a version we have no schema for: talk with the closest one we know
		for _, v := range cfg.Schemas.Versions("bssci") {
			if pv, _ := version.Parse(v); pv.Major == req.Major {
				sch, _ = cfg.Schemas.Get("bssci", v)
			}
		}
	}
	if sch == nil { // other major version: frame and connect with the highest schema we have
		vs := cfg.Schemas.Versions("bssci")
		if len(vs) == 0 {
			return nil, fmt.Errorf("sim-bs: no BSSCI schema loaded")
		}
		sch, _ = cfg.Schemas.Get("bssci", vs[len(vs)-1])
	}
	b := &BS{cfg: cfg, addr: addr, sch: sch, req: req, known: map[string]Propagated{},
		queue: map[string][]*Downlink{}, rxQuery: map[string]bool{}}
	if err := b.connect(ctx, nil); err != nil {
		return nil, err
	}
	return b, nil
}

// connect opens the connection and runs the connect operation. With prev it asks to
// resume that session.
func (b *BS) connect(ctx context.Context, prev *session.State) error {
	d := &tls.Dialer{Config: b.cfg.TLS}
	conn, err := d.DialContext(ctx, "tcp", b.addr)
	if err != nil {
		return err
	}
	eng, err := engine.New(engine.Config{Schema: b.sch, Side: engine.Opener, Handler: b.handle, Trace: b.cfg.Trace,
		ConnName: "sim-bs/" + b.cfg.EUI.String(), ResponseTimeout: b.cfg.Timeout, Mode: engine.Strict})
	if err != nil {
		conn.Close()
		return err
	}
	go func() { _ = eng.Run(context.Background(), conn) }()
	fields, uuid := session.ConnectFields(prev, "snBsUuid", "snBsOpId", "snScOpId")
	for k, v := range map[string]any{"version": b.cfg.Version, "bsEui": uint64(b.cfg.EUI), "bidi": b.cfg.Bidi, "bsClass": b.cfg.Class,
		"vendor": "simple-sc-ac", "model": "sim-bs"} {
		fields[k] = v
	}
	resumed := false
	rsp, err := eng.CallCheck(ctx, "con", b.sch.Fit(b.sch.Operations["con"], schema.Init, fields), func(rsp map[string]any) *engine.OpError {
		answered, _ := rsp["version"].(string)
		if answered == "" {
			answered = b.cfg.Version
		}
		av, err := version.Parse(answered)
		if err != nil || !av.Compatible(b.req) {
			code := b.cfg.RefuseCode
			if code == 0 {
				code = engine.EPROTONOSUPPORT
			}
			return engine.Errorf(code, "sim-bs speaks %s only", b.cfg.Version)
		}
		if r, _ := rsp["snResume"].(bool); r {
			sc, _ := schema.AsBytes(rsp["snScUuid"])
			if prev == nil || !bytes.Equal(sc, prev.PeerUUID) {
				return engine.Errorf(engine.EPERM, "Session resume attempt with mismatching session UUID")
			}
			resumed = true
		}
		return nil
	})
	if err != nil {
		eng.Close()
		conn.Close()
		return err
	}
	if resumed {
		if err := eng.ContinueIDs(prev.NextOwn); err != nil {
			eng.Close()
			conn.Close()
			return err
		}
	} else { // a new session: the state of the previous one is gone
		b.mu.Lock()
		b.known, b.queue, b.rxQuery = map[string]Propagated{}, map[string][]*Downlink{}, map[string]bool{}
		b.mu.Unlock()
	}
	sc, _ := schema.AsBytes(rsp["snScUuid"])
	b.mu.Lock()
	b.eng, b.conn, b.Resumed = eng, conn, resumed
	b.state = session.State{OwnUUID: uuid, PeerUUID: sc}
	b.Session, _ = rsp["version"].(string)
	if b.Session == "" {
		b.Session = b.cfg.Version
	}
	b.mu.Unlock()
	go b.expire(eng)
	return nil
}

// Drop cuts the connection without a disconnect, as a network failure would.
func (b *BS) Drop() {
	b.conn.Close()
	<-b.eng.Done()
}

// Reconnect connects again after a Drop. With resume it asks to resume the previous
// session, Resumed tells whether the SC agreed.
func (b *BS) Reconnect(ctx context.Context, resume bool) error {
	var prev *session.State
	if resume {
		st := b.state
		st.NextOwn, st.LastPeer, st.PeerSeen = b.eng.IDs()
		prev = &st
	}
	return b.connect(ctx, prev)
}

// Close ends the connection.
func (b *BS) Close() { b.eng.Close(); b.conn.Close() }

// Done is closed when the connection ended.
func (b *BS) Done() <-chan struct{} { return b.eng.Done() }

func (b *BS) handle(_ context.Context, op *schema.Operation, msg map[string]any) (map[string]any, *engine.OpError) {
	eui := func() string { u, _ := schema.AsUint64(msg["epEui"]); return idt.EUI64(u).String() }
	switch op.Command {
	case "attPrp":
		sh, _ := schema.AsUint64(msg["shAddr"])
		key, _ := schema.AsBytes(msg["nwkSnKey"])
		b.mu.Lock()
		b.known[eui()] = Propagated{ShAddr: sh, NwkSnKey: key}
		b.mu.Unlock()
		return map[string]any{}, nil
	case "detPrp":
		b.mu.Lock()
		b.known[eui()] = Propagated{Detached: true}
		b.mu.Unlock()
		return map[string]any{}, nil
	case "dlDataQue":
		return b.onQueue(msg)
	case "dlDataRev":
		return b.onRevoke(msg)
	case "dlRxStatQry":
		b.mu.Lock()
		b.rxQuery[eui()] = true
		b.mu.Unlock()
		return map[string]any{}, nil
	case "status":
		b.mu.Lock()
		b.polls++
		b.mu.Unlock()
		return b.sch.Fit(op, schema.Response, map[string]any{
			"code": uint64(0), "message": "ok", "time": uint64(time.Now().UnixNano()), "dutyCycle": 0.0, "uptime": uint64(1),
		}), nil
	}
	return nil, engine.Errorf(engine.EOPNOTSUPP, "sim-bs does not handle %s", op.Command)
}

// Known returns what the SC propagated for an end-point.
func (b *BS) Known(ep string) (Propagated, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	p, ok := b.known[ep]
	return p, ok
}

// StatusPolls counts the status operations of the SC.
func (b *BS) StatusPolls() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.polls
}

// EndPoint is a simulated end-point.
type EndPoint struct {
	EUI       idt.EUI64
	NwkKey    []byte // pre-shared network key, generated for tests
	AttachCnt uint32
	PacketCnt uint32
	DlOpen    bool // uplinks open a downlink window
	MissDL    bool // the end-point misses the downlinks sent to it: the next uplink has dlAck false
	ackNext   bool // the next uplink acknowledges the downlink of the last window
}

// AttachResult is what the SC answered.
type AttachResult struct {
	ShAddr   uint64
	NwkSnKey []byte
	Expected []byte // session key the end-point derives itself
}

// Attach sends an over-the-air attach request of ep. The signature is computed from the
// network key, as the end-point would do it.
func (b *BS) Attach(ctx context.Context, ep *EndPoint, snr, rssi float64) (AttachResult, error) {
	ep.AttachCnt++
	nonce := make([]byte, 4)
	_, _ = rand.Read(nonce)
	sign, err := mcrypto.AttachSignature(ep.NwkKey, uint64(ep.EUI), ep.AttachCnt)
	if err != nil {
		return AttachResult{}, err
	}
	op := b.sch.Operations["att"]
	rsp, err := b.eng.Call(ctx, "att", b.sch.Fit(op, schema.Init, map[string]any{
		"epEui": uint64(ep.EUI), "rxTime": uint64(time.Now().UnixNano()), "attachCnt": uint64(ep.AttachCnt),
		"snr": snr, "rssi": rssi, "nonce": nonce, "sign": sign[:], "dualChan": false, "repetition": false,
		"wideCarrOff": false, "longBlkDist": false, "profile": "eu1", "eqSnr": b.eqSnr(),
	}))
	if err != nil {
		return AttachResult{}, err
	}
	exp, _ := mcrypto.SessionKey(ep.NwkKey, uint64(ep.EUI), nonce, sign[:])
	key, _ := schema.AsBytes(rsp["nwkSnKey"])
	sh, _ := schema.AsUint64(rsp["shAddr"])
	ep.PacketCnt = 0
	return AttachResult{ShAddr: sh, NwkSnKey: key, Expected: exp[:]}, nil
}

// Uplink sends one uplink of ep with the given packet counter. With ep.DlOpen the
// downlink window that follows sends the first downlink of ep queued before the uplink.
func (b *BS) Uplink(ctx context.Context, ep *EndPoint, packetCnt uint32, data []byte, snr, rssi float64) error {
	op := b.sch.Operations["ulData"]
	ack := ep.ackNext
	ep.ackNext = false
	window := func(context.Context) {}
	if ep.DlOpen {
		window = b.window(ep, packetCnt)
	}
	_, err := b.eng.Call(ctx, "ulData", b.sch.Fit(op, schema.Init, map[string]any{
		"epEui": uint64(ep.EUI), "rxTime": uint64(time.Now().UnixNano()), "packetCnt": uint64(packetCnt),
		"snr": snr, "rssi": rssi, "userData": data, "dlOpen": ep.DlOpen, "responseExp": false, "dlAck": ack,
		"profile": "eu1", "mode": "ulp", "eqSnr": b.eqSnr(),
	}))
	if err != nil {
		return err
	}
	if ack {
		b.report(ctx, "dlRxAck", map[string]any{"epEui": uint64(ep.EUI), "rxTime": uint64(time.Now().UnixNano()),
			"packetCnt": uint64(packetCnt), "dlClass": "a"})
	}
	b.mu.Lock()
	query := b.rxQuery[ep.EUI.String()]
	delete(b.rxQuery, ep.EUI.String())
	b.mu.Unlock()
	if query {
		b.report(ctx, "dlRxStat", map[string]any{"epEui": uint64(ep.EUI), "rxTime": uint64(time.Now().UnixNano()),
			"packetCnt": uint64(packetCnt), "dlRxSnr": snr - 2, "dlRxRssi": rssi - 3})
	}
	window(ctx)
	return nil
}

// Detach sends a detach request of ep with the packet counter ep.PacketCnt. The end-point
// signature is not defined in the documents available, so it is zeros.
func (b *BS) Detach(ctx context.Context, ep *EndPoint, snr, rssi float64) error {
	return b.DetachCheck(ctx, ep, snr, rssi, nil)
}

// DetachCheck is Detach with a function that runs after detRsp and before detCmp. When it
// returns an error, the base station answers with that error instead of detCmp, as it
// would when it cannot send the Detach Accept.
func (b *BS) DetachCheck(ctx context.Context, ep *EndPoint, snr, rssi float64, beforeCmp func() *engine.OpError) error {
	op := b.sch.Operations["det"]
	var check func(map[string]any) *engine.OpError
	if beforeCmp != nil {
		check = func(map[string]any) *engine.OpError { return beforeCmp() }
	}
	_, err := b.eng.CallCheck(ctx, "det", b.sch.Fit(op, schema.Init, map[string]any{
		"epEui": uint64(ep.EUI), "rxTime": uint64(time.Now().UnixNano()), "packetCnt": uint64(ep.PacketCnt),
		"snr": snr, "rssi": rssi, "sign": []byte{0, 0, 0, 0}, "eqSnr": b.eqSnr(),
	}), check)
	return err
}

// eqSnr is the eqSnr field of a reception, nil (not sent) unless Config.EqSnr is set.
func (b *BS) eqSnr() any {
	if b.cfg.EqSnr == nil {
		return nil
	}
	return *b.cfg.EqSnr
}

// Disconnect ends the session gracefully on 1.1 and closes the connection on 1.0.
func (b *BS) Disconnect(ctx context.Context) error {
	if _, ok := b.sch.Operations["discon"]; ok {
		if _, err := b.eng.Call(ctx, "discon", nil); err != nil && !errors.Is(err, engine.ErrClosed) {
			return err
		}
	}
	b.Close()
	return nil
}
