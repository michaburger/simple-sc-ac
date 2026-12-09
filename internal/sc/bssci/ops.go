package bssci

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/michaburger/simple-sc-ac/internal/common/idt"
	"github.com/michaburger/simple-sc-ac/internal/common/mcrypto"
	"github.com/michaburger/simple-sc-ac/internal/proto/engine"
	"github.com/michaburger/simple-sc-ac/internal/proto/schema"
	"github.com/michaburger/simple-sc-ac/internal/sc/registry"
)

func euiText(v any) (string, bool) {
	u, ok := schema.AsUint64(v)
	if !ok {
		return "", false
	}
	return idt.EUI64(u).String(), true
}

func euiNum(s string) uint64 {
	e, _ := idt.ParseEUI64(s)
	return uint64(e)
}

func flag(m map[string]any, k string) bool { b, _ := m[k].(bool); return b }

func keyBytes(hexKey string) []byte {
	b, _ := hex.DecodeString(hexKey)
	return b
}

// onAttach checks an over-the-air attach request (signature, counter) and answers with
// the session key. The registry is changed only when the base station completes the
// operation.
func (sess *Session) onAttach(msg map[string]any) (map[string]any, *engine.OpError) {
	s := sess.srv
	if sess.State != "enabled" {
		return nil, engine.Errorf(engine.EPERM, "base station not accepted yet")
	}
	eui, _ := euiText(msg["epEui"])
	ep, err := s.cfg.Registry.EndPoint(eui)
	if err != nil {
		sess.log.Info("attach of unknown end-point", "epEui", eui)
		return nil, engine.Errorf(engine.EOPNOTSUPP, "End Point unknown")
	}
	if !ep.Bidi() {
		return nil, engine.Errorf(engine.EPERM, "unidirectional end-point cannot attach over the air")
	}
	cnt, _ := schema.AsUint64(msg["attachCnt"])
	nonce, _ := schema.AsBytes(msg["nonce"])
	sign, _ := schema.AsBytes(msg["sign"])
	ok, err := mcrypto.VerifyAttachSignature(keyBytes(ep.NwkKey), euiNum(eui), uint32(cnt), sign)
	if err != nil || !ok {
		sess.log.Warn("attach refused: signature invalid", "epEui", eui, "attachCnt", cnt)
		return nil, engine.Errorf(engine.EPERM, "End Point signature invalid")
	}
	// A copy of the same attach from another base station is checked before the counter:
	// when the first base station completed the attach just before, the counter is no
	// longer above the stored one, but the copy is no replay.
	if s.attachClaimedByOther(eui, sess.BSEui, int64(cnt)) {
		sess.log.Info("attach handled by another base station", "epEui", eui, "attachCnt", cnt)
		return nil, engine.Errorf(engine.EINPROGRESS, "Attachment handled by other Base Station")
	}
	if int64(cnt) <= ep.AttachCnt {
		sess.log.Warn("attach refused: attach counter not increased", "epEui", eui, "attachCnt", cnt, "last", ep.AttachCnt)
		return nil, engine.Errorf(engine.EPERM, "attach counter %d not above %d", cnt, ep.AttachCnt)
	}
	if !s.claimAttach(eui, sess.BSEui, int64(cnt)) {
		return nil, engine.Errorf(engine.EINPROGRESS, "Attachment handled by other Base Station")
	}
	sk, err := mcrypto.SessionKey(keyBytes(ep.NwkKey), euiNum(eui), nonce, sign)
	if err != nil {
		return nil, engine.Errorf(engine.EINVAL, "%v", err)
	}
	link := registry.EndPoint{DualChan: flag(msg, "dualChan"), Repetition: flag(msg, "repetition"), WideCarrOff: flag(msg, "wideCarrOff"), LongBlkDist: flag(msg, "longBlkDist")}
	fields := map[string]any{
		"nwkSnKey": sk[:], "epClass": ep.Class, "syncBurst": false,
		"dualChan": link.DualChan, "repetition": link.Repetition, "wideCarrOff": link.WideCarrOff, "longBlkDist": link.LongBlkDist,
	}
	var sh int
	if v, ok := schema.AsUint64(msg["shAddr"]); ok {
		sh = int(v) // assigned by the base station
	} else {
		sh = s.allocShortAddr(eui)
		fields["shAddr"] = uint64(sh)
	}
	id, _ := schema.AsInt64(msg["opId"])
	rec := reception(sess.BSEui, msg)
	sess.observeReception(eui, rec)
	sess.mu.Lock()
	link.EUI = eui
	sess.pending[id] = pendingAttach{ep: link, attachCnt: int64(cnt), snKey: strings.ToUpper(hex.EncodeToString(sk[:])), shAddr: sh,
		nonce: nonce, sign: sign, rec: rec}
	sess.mu.Unlock()
	op := sess.sch.Operations["att"]
	return sess.sch.Fit(op, schema.Response, fields), nil
}

// claimAttach gives the attach of an end-point with one attach counter to one base station
// for twice the response timeout. The claim is kept after the attach completed, so that a
// late copy from another base station gets EINPROGRESS and not EPERM, like claimDetach.
func (s *Server) claimAttach(ep, bs string, cnt int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.attaches[ep]
	if ok && c.bs != bs && c.cnt == cnt && time.Now().Before(c.until) {
		return false
	}
	s.attaches[ep] = attachClaim{bs: bs, cnt: cnt, until: time.Now().Add(s.cfg.ResponseTimeout * 2)}
	return true
}

// attachClaimedByOther reports whether another base station holds the claim for this
// attach (same end-point and attach counter) within the claim window.
func (s *Server) attachClaimedByOther(ep, bs string, cnt int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.attaches[ep]
	return ok && c.bs != bs && c.cnt == cnt && time.Now().Before(c.until)
}

// releaseAttach drops the claim of a base station whose attach did not complete, so that
// a copy from another base station can still answer the end-point.
func (s *Server) releaseAttach(ep, bs string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c, ok := s.attaches[ep]; ok && c.bs == bs {
		delete(s.attaches, ep)
	}
}

// allocShortAddr picks a short address that no other attached end-point uses, starting
// from a value derived from the EUI. Short addresses need not be unique, but unique ones
// keep the signature search of the base station short.
func (s *Server) allocShortAddr(eui string) int {
	h := sha256.Sum256([]byte(eui))
	start := int(binary.BigEndian.Uint16(h[:2]))
	for i := 0; i < 1<<16; i++ {
		a := (start + i) & 0xFFFF
		if used, err := s.cfg.Registry.ShortAddrInUse(a, eui); err == nil && !used {
			return a
		}
	}
	return start
}

func (s *Server) commitAttach(sess *Session, pa pendingAttach) {
	eui := pa.ep.EUI
	if err := s.cfg.Registry.Attached(eui, pa.attachCnt, pa.snKey, pa.shAddr, pa.ep, sess.BSEui); err != nil {
		sess.log.Error("attach not stored", "epEui", eui, "err", err)
		return
	}
	// The claim stays until its window ends: a late copy from another base station is
	// answered with EINPROGRESS (claimAttach).
	sess.log.Info("end-point attached", "epEui", eui, "shAddr", idt.ShortAddr(pa.shAddr).String(), "attachCnt", pa.attachCnt)
	if ep, err := s.cfg.Registry.EndPoint(eui); err == nil {
		s.propagate(ep, sess.BSEui)
		if s.cfg.Events != nil {
			s.cfg.Events.Attached(ep, AttachInfo{BSEui: sess.BSEui, AttachCnt: pa.attachCnt, Nonce: pa.nonce, Sign: pa.sign, ShAddr: pa.shAddr, Reception: pa.rec})
		}
	}
}

// reception collects the reception fields of a message from a base station.
func reception(bs string, msg map[string]any) registry.Reception {
	rx, _ := schema.AsInt64(msg["rxTime"])
	rec := registry.Reception{BSEui: bs, RxNs: rx, SNR: num(msg["snr"]), RSSI: num(msg["rssi"]), Extra: map[string]any{}}
	for _, k := range []string{"eqSnr", "profile", "mode", "rxDuration", "subpackets", "snrSymMin", "snrSymMinIdx", "frequency", "nSubPck", "nSubPckLowSnr", "nSubPckLowRssi", "pattNum"} {
		if v, ok := msg[k]; ok {
			rec.Extra[k] = v
		}
	}
	return rec
}

// onDetach answers an over-the-air detach request. Several base stations may hear the same
// detach: the first det of an end-point and packet counter wins (claimDetach), the others
// get EINPROGRESS "Detachment handled by other Base Station" (BSSCI 1.1, Detach, errors;
// BSSCI 1.0 allows an error in any operation, 5.17). Otherwise every base station sends a
// Detach Accept in the same downlink window and the end-point decodes none. The registry
// changes only on detCmp of the claiming base station, in complete.
//
// A det of an end-point that is already detached is answered with detRsp again, without
// any change, so that an end-point that missed the Detach Accept and repeats its Detach
// Request can finish. ETSI TS 103 357-2 V2.1.1, 4.5.2.2.5: "A detach request from an
// end-point shall be answered with a detach accept control segment by the base station",
// with no exception for an end-point the network already detached. The standard does not
// say whether the end-point repeats a detach request (4.5.3.2 neither).
//
// How the SC computes the signature for the end-point in the response is not described in
// the specification, so it sends zeros and logs it.
func (sess *Session) onDetach(msg map[string]any) (map[string]any, *engine.OpError) {
	s := sess.srv
	if sess.State != "enabled" {
		return nil, engine.Errorf(engine.EPERM, "base station not accepted yet")
	}
	eui, _ := euiText(msg["epEui"])
	ep, err := s.cfg.Registry.EndPoint(eui)
	if err != nil || ep.State == "registered" {
		return nil, engine.Errorf(engine.EOPNOTSUPP, "End Point unknown")
	}
	pc, _ := schema.AsInt64(msg["packetCnt"])
	if !s.claimDetach(eui, sess.BSEui, pc) {
		sess.log.Info("detach handled by another base station", "epEui", eui, "packetCnt", pc)
		return nil, engine.Errorf(engine.EINPROGRESS, "Detachment handled by other Base Station")
	}
	sess.log.Warn("detach: response signature not defined in the specification, sending zeros", "epEui", eui)
	if ep.State == "detached" {
		sess.log.Info("detach of a detached end-point answered again", "epEui", eui, "packetCnt", pc)
		return map[string]any{"sign": []byte{0, 0, 0, 0}}, nil
	}
	id, _ := schema.AsInt64(msg["opId"])
	sign, _ := schema.AsBytes(msg["sign"])
	rec := reception(sess.BSEui, msg)
	sess.observeReception(eui, rec)
	sess.mu.Lock()
	if sess.pendingDet == nil {
		sess.pendingDet = map[int64]pendingDetach{}
	}
	sess.pendingDet[id] = pendingDetach{eui: eui, attachCnt: ep.AttachCnt, packetCnt: pc, sign: sign, rec: rec}
	sess.mu.Unlock()
	return map[string]any{"sign": []byte{0, 0, 0, 0}}, nil
}

// pendingDetach is a detach answered with detRsp, committed on detCmp.
type pendingDetach struct {
	eui       string
	attachCnt int64
	packetCnt int64
	sign      []byte
	rec       registry.Reception
}

// claimDetach gives the detach of an end-point with one packet counter to one base station
// for twice the response timeout. The claim is kept after the detach completed, so that a
// late copy from another base station is refused and not answered as a repeated detach.
func (s *Server) claimDetach(ep, bs string, cnt int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.detaches[ep]
	if ok && c.bs != bs && c.cnt == cnt && time.Now().Before(c.until) {
		return false
	}
	s.detaches[ep] = attachClaim{bs: bs, cnt: cnt, until: time.Now().Add(s.cfg.ResponseTimeout * 2)}
	return true
}

// releaseDetach drops the claim of a base station whose detach did not complete.
func (s *Server) releaseDetach(ep, bs string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c, ok := s.detaches[ep]; ok && c.bs == bs {
		delete(s.detaches, ep)
	}
}

// commitDetach changes the registry after detCmp, reports the detach once and sends detPrp
// to the other base stations.
func (s *Server) commitDetach(sess *Session, pd pendingDetach) {
	ep, err := s.cfg.Registry.EndPoint(pd.eui)
	if err != nil || ep.State != "attached" || ep.AttachCnt != pd.attachCnt {
		sess.log.Info("detach completed after the end-point changed, ignored", "epEui", pd.eui)
		return
	}
	if err := s.cfg.Registry.Detached(pd.eui); err != nil {
		sess.log.Error("detach not stored", "epEui", pd.eui, "err", err)
		return
	}
	sess.log.Info("end-point detached", "epEui", pd.eui, "packetCnt", pd.packetCnt)
	if s.cfg.Events != nil {
		s.cfg.Events.Detached(pd.eui, DetachInfo{BSEui: sess.BSEui, AttachCnt: ep.AttachCnt, PacketCnt: pd.packetCnt, Sign: pd.sign, Reception: pd.rec})
	}
	go s.propagateDetach(pd.eui, sess.BSEui)
}

// onUplink feeds an uplink into the deduplication. It always answers, so that the base
// station does not repeat it, and drops uplinks it cannot use. Dropped uplinks are counted
// once per end-point and packet counter, however many base stations deliver them.
func (sess *Session) onUplink(msg map[string]any) (map[string]any, *engine.OpError) {
	s := sess.srv
	eui, _ := euiText(msg["epEui"])
	cnt, _ := schema.AsUint64(msg["packetCnt"])
	if sess.State != "enabled" {
		sess.log.Info("uplink from a pending base station dropped", "epEui", eui)
		return map[string]any{}, nil
	}
	ep, err := s.cfg.Registry.EndPoint(eui)
	if err != nil || ep.State != "attached" {
		if s.dedup.dropOnce(eui, int64(cnt)) {
			if err != nil {
				s.droppedUnknown.Add(1)
			} else {
				_ = s.cfg.Registry.CountDropped(eui, false)
			}
		}
		sess.log.Info("uplink of an unknown or detached end-point dropped", "epEui", eui, "packetCnt", cnt)
		return map[string]any{}, nil
	}
	data, _ := schema.AsBytes(msg["userData"])
	format, _ := schema.AsInt64(msg["format"])
	rec := reception(sess.BSEui, msg)
	sess.observeReception(eui, rec)
	flags := [3]bool{flag(msg, "dlOpen"), flag(msg, "responseExp"), flag(msg, "dlAck")}
	if !s.dedup.add(eui, int64(cnt), ep.LastPacketCnt, rec, data, format, flags) {
		if s.dedup.dropOnce(eui, int64(cnt)) {
			_ = s.cfg.Registry.CountDropped(eui, true)
		}
		if s.warnReplay(eui) {
			sess.log.Warn("uplink with an old packet counter dropped (replay protection). If the end-point reset its counter, reset it at the SC with POST /api/endpoints/{eui}/reset-packet-counter",
				"epEui", eui, "packetCnt", cnt, "last", ep.LastPacketCnt)
		} else {
			sess.log.Debug("uplink with an old packet counter dropped", "epEui", eui, "packetCnt", cnt, "last", ep.LastPacketCnt)
		}
	}
	return map[string]any{}, nil
}

// warnReplay reports whether a replay drop of an end-point is logged at WARN: once per
// end-point and hour.
func (s *Server) warnReplay(eui string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t, ok := s.replayWarn[eui]; ok && time.Since(t) < time.Hour {
		return false
	}
	s.replayWarn[eui] = time.Now()
	return true
}

// DroppedUnknown returns the number of uplinks dropped because no end-point with the EUI
// is registered, since the start.
func (s *Server) DroppedUnknown() int64 { return s.droppedUnknown.Load() }

// ResetPacketCounter makes the SC accept the next uplink of an end-point whatever its
// packet counter, for a class Z end-point that restarted its counter (D-36 stays: the SC
// never does this by itself). It sends attPrp again to every base station, so that they
// start over too. It weakens the replay protection once and is logged as a security event.
func (s *Server) ResetPacketCounter(eui string) (registry.EndPoint, error) {
	before, err := s.cfg.Registry.EndPoint(eui)
	if err != nil {
		return before, err
	}
	if err := s.cfg.Registry.ResetPacketCounter(eui); err != nil {
		return before, err
	}
	s.cfg.Log.Warn("security: packet counter of an end-point reset by the administrator, the next uplink is accepted with any packet counter",
		"epEui", eui, "lastPacketCnt", before.LastPacketCnt)
	ep, err := s.cfg.Registry.EndPoint(eui)
	if err == nil {
		s.propagate(ep, "")
	}
	return ep, err
}

func num(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case float32:
		return float64(x)
	}
	if i, ok := schema.AsInt64(v); ok {
		return float64(i)
	}
	return 0
}

func (s *Server) storeUplink(u registry.Uplink) {
	id, err := s.cfg.Registry.StoreUplink(u)
	if err != nil {
		s.cfg.Log.Error("uplink not stored", "epEui", u.EPEui, "err", err)
		return
	}
	u.ID = id
	bss := make([]string, len(u.Receptions))
	for i, r := range u.Receptions {
		bss[i] = r.BSEui
	}
	s.cfg.Log.Info("uplink", "epEui", u.EPEui, "packetCnt", u.PacketCnt, "bytes", len(u.Payload)/2, "baseStations", bss)
	if ep, err := s.cfg.Registry.EndPoint(u.EPEui); err == nil {
		_ = s.cfg.Registry.Count(ep.OwnerAC, "uplinks", 1)
		_ = s.cfg.Registry.Active(ep.OwnerAC, u.EPEui)
	}
	if s.cfg.Events != nil {
		s.cfg.Events.Uplink(u)
	}
}

// propagate sends the attachment of an end-point to every enabled base station except one.
func (s *Server) propagate(ep registry.EndPoint, except string) {
	for _, sess := range s.Sessions() {
		if sess.BSEui == except || sess.State != "enabled" {
			continue
		}
		go sess.attPrp(context.Background(), ep)
	}
}

func (s *Server) propagateDetach(eui, except string) {
	for _, sess := range s.Sessions() {
		if sess.BSEui == except || sess.State != "enabled" {
			continue
		}
		op := sess.sch.Operations["detPrp"]
		if _, err := sess.eng.Call(context.Background(), "detPrp", sess.sch.Fit(op, schema.Init, map[string]any{"epEui": euiNum(eui)})); err != nil {
			sess.log.Warn("detach propagate failed", "epEui", eui, "err", err)
		}
	}
}

func (sess *Session) attPrp(ctx context.Context, ep registry.EndPoint) {
	s := sess.srv
	if ep.State != "attached" || ep.ShAddr == nil {
		return
	}
	last := ep.LastPacketCnt
	if last < 0 {
		last = 0
	}
	op := sess.sch.Operations["attPrp"]
	fields := sess.sch.Fit(op, schema.Init, map[string]any{
		"epEui": euiNum(ep.EUI), "bidi": ep.Bidi(), "epClass": ep.Class, "nwkSnKey": keyBytes(ep.NwkSnKey),
		"shAddr": uint64(*ep.ShAddr), "lastPacketCnt": uint64(last), "dualChan": ep.DualChan, "repetition": ep.Repetition,
		"wideCarrOff": ep.WideCarrOff, "longBlkDist": ep.LongBlkDist, "syncBurst": false,
	})
	if _, err := sess.eng.Call(ctx, "attPrp", fields); err != nil {
		sess.log.Warn("attach propagate failed", "epEui", ep.EUI, "err", err)
		_ = s.cfg.Registry.Unpropagated(ep.EUI, sess.BSEui)
		return
	}
	_ = s.cfg.Registry.Propagated(ep.EUI, sess.BSEui)
	sess.log.Info("attachment propagated", "epEui", ep.EUI)
}

// syncEndPoints propagates every attached end-point to a base station after its connect.
// A base station in a new session holds no attachment until it confirms the attPrp.
func (s *Server) syncEndPoints(ctx context.Context, sess *Session) {
	_ = s.cfg.Registry.ForgetAttachments(sess.BSEui)
	eps, err := s.cfg.Registry.EndPoints(true)
	if err != nil {
		sess.log.Error("state sync", "err", err)
		return
	}
	for _, ep := range eps {
		sess.attPrp(ctx, ep)
	}
}

// PropagateEndPoint sends a pre-attached or re-registered end-point to all base stations.
func (s *Server) PropagateEndPoint(eui string) {
	if ep, err := s.cfg.Registry.EndPoint(eui); err == nil {
		s.propagate(ep, "")
	}
}

// RevokeEndPoint detaches an end-point at all base stations.
func (s *Server) RevokeEndPoint(eui string) { s.propagateDetach(eui, "") }

func (s *Server) pollStatus(ctx context.Context, sess *Session) {
	t := time.NewTicker(s.cfg.StatusInterval)
	defer t.Stop()
	poll := func() {
		rsp, err := sess.eng.Call(ctx, "status", nil)
		if err != nil {
			sess.log.Warn("status failed", "err", err)
			return
		}
		_ = s.cfg.Registry.SetStatus(sess.BSEui, rsp)
	}
	poll()
	for {
		select {
		case <-ctx.Done():
			return
		case <-sess.eng.Done():
			return
		case <-t.C:
			poll()
		}
	}
}

// dedup merges receptions of the same uplink from several base stations within a window.
// Windows are closed in the order they were opened, by one goroutine, so that uplinks are
// passed on in the order they arrived.
type dedup struct {
	window  time.Duration
	flush   func(registry.Uplink)
	mu      sync.Mutex
	open    map[string]*registry.Uplink
	order   []dedupEntry
	wake    chan struct{}
	dropped map[string]time.Time // dropped uplinks, until the end of their window
}

type dedupEntry struct {
	key      string
	deadline time.Time
}

func newDedup(window time.Duration, flush func(registry.Uplink)) *dedup {
	d := &dedup{window: window, flush: flush, open: map[string]*registry.Uplink{}, wake: make(chan struct{}, 1), dropped: map[string]time.Time{}}
	go d.loop()
	return d
}

func (d *dedup) loop() {
	for {
		d.mu.Lock()
		var wait time.Duration = time.Hour
		if len(d.order) > 0 {
			wait = time.Until(d.order[0].deadline)
		}
		d.mu.Unlock()
		if wait > 0 {
			select {
			case <-time.After(wait):
			case <-d.wake:
				continue
			}
		}
		d.mu.Lock()
		var due []registry.Uplink
		for len(d.order) > 0 && !time.Now().Before(d.order[0].deadline) {
			e := d.order[0]
			d.order = d.order[1:]
			if u, ok := d.open[e.key]; ok {
				due = append(due, *u)
				delete(d.open, e.key)
			}
		}
		d.mu.Unlock()
		for _, u := range due {
			d.flush(u)
		}
	}
}

// add returns false when the uplink is older than the last stored one and not part of an
// open window.
func (d *dedup) add(ep string, cnt, last int64, rec registry.Reception, data []byte, format int64, flags [3]bool) bool {
	key := ep + "/" + strconv.FormatInt(cnt, 10)
	d.mu.Lock()
	defer d.mu.Unlock()
	if u, ok := d.open[key]; ok {
		u.Receptions = append(u.Receptions, rec)
		return true
	}
	if cnt <= last {
		return false
	}
	d.open[key] = &registry.Uplink{EPEui: ep, PacketCnt: cnt, RxNs: rec.RxNs, Format: format, Payload: strings.ToUpper(hex.EncodeToString(data)), Receptions: []registry.Reception{rec},
		DlOpen: flags[0], ResponseExp: flags[1], DlAck: flags[2]}
	d.order = append(d.order, dedupEntry{key: key, deadline: time.Now().Add(d.window)})
	select {
	case d.wake <- struct{}{}:
	default:
	}
	return true
}

// dropOnce reports whether a dropped uplink is the first copy of its end-point and packet
// counter within the window, so that it is counted once.
func (d *dedup) dropOnce(ep string, cnt int64) bool {
	key := ep + "/" + strconv.FormatInt(cnt, 10)
	now := time.Now()
	d.mu.Lock()
	defer d.mu.Unlock()
	for k, until := range d.dropped {
		if now.After(until) {
			delete(d.dropped, k)
		}
	}
	if _, ok := d.dropped[key]; ok {
		return false
	}
	d.dropped[key] = now.Add(d.window)
	return true
}
