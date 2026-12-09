package bssci

import (
	"context"
	"errors"
	"time"

	"github.com/michaburger/simple-sc-ac/internal/proto/engine"
	"github.com/michaburger/simple-sc-ac/internal/proto/schema"
	"github.com/michaburger/simple-sc-ac/internal/sc/registry"
)

// downlinkTimeout bounds a downlink operation towards a base station. It is shorter than
// the usual response timeout, so that the answer reaches the Application Center in time.
const downlinkTimeout = 3 * time.Second

// errNoBS is the SCACI error when no base station can take a downlink.
var errNoBS = engine.Errorf(engine.EOPNOTSUPP, "No Base Station available for DL")

func (s *Server) session(bsEui string) *Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessions[bsEui]
}

func (sess *Session) canDownlink() bool {
	select {
	case <-sess.ready:
	default:
		return false
	}
	return sess.State == "enabled" && sess.Bidi
}

// pickBS chooses the base station for a downlink of an end-point: the requested one,
// otherwise the one with the best reception of the last uplink that is connected and
// can send. Only a base station that holds the attachment of the end-point qualifies
// (the attach went through it, or it confirmed the attPrp): another one would refuse the
// downlink as "End Point unknown" anyway.
func (s *Server) pickBS(epEui, want string) (*Session, *engine.OpError) {
	usable := func(bs string) bool {
		sess := s.session(bs)
		if sess == nil || !sess.canDownlink() {
			return false
		}
		ok, err := s.cfg.Registry.AttachedAt(epEui, bs)
		return err == nil && ok
	}
	if want != "" {
		if usable(want) {
			return s.session(want), nil
		}
		return nil, errNoBS
	}
	recs, err := s.cfg.Registry.Receptions(epEui)
	if err != nil {
		return nil, engine.Errorf(engine.EINVAL, "%v", err)
	}
	for _, r := range recs {
		if usable(r.BSEui) {
			return s.session(r.BSEui), nil
		}
	}
	return nil, errNoBS
}

// asOpError keeps the code of an error the base station answered.
func asOpError(err error) *engine.OpError {
	var oe *engine.OpError
	if errors.As(err, &oe) {
		return oe
	}
	return engine.Errorf(engine.ETIMEDOUT, "base station: %v", err)
}

// QueueDownlink forwards a dlDataQue of an Application Center to one base station. msg
// holds the SCACI fields; the base station gets the fields its BSSCI version defines,
// with a queue ID of the SC. cntDepend and the packet counter arrays pass unchanged. A
// refused request stays in the registry with state failed, the code and the message.
func (s *Server) QueueDownlink(ctx context.Context, acEui, epEui string, msg map[string]any) *engine.OpError {
	want, _ := euiText(msg["bsEui"]) // "" when the AC leaves the choice to the SC
	acQue, _ := schema.AsInt64(msg["queId"])
	sess, oe := s.pickBS(epEui, want)
	if oe != nil {
		_ = s.cfg.Registry.AddFailedDownlink(registry.Downlink{ACEui: acEui, ACQueID: acQue, EPEui: epEui, BSEui: want}, oe.Code, oe.Message)
		s.cfg.Log.Info("downlink refused", "epEui", epEui, "bsEui", want, "acEui", acEui, "acQueId", acQue, "err", oe)
		return oe
	}
	id, err := s.cfg.Registry.AddDownlink(registry.Downlink{ACEui: acEui, ACQueID: acQue, EPEui: epEui, BSEui: sess.BSEui})
	if err != nil {
		return engine.Errorf(engine.EINVAL, "%v", err)
	}
	values := make(map[string]any, len(msg))
	for k, v := range msg {
		values[k] = v
	}
	values["queId"] = uint64(id)
	delete(values, "bsEui")
	fields := sess.sch.Fit(sess.sch.Operations["dlDataQue"], schema.Init, values)
	ctx, cancel := context.WithTimeout(ctx, downlinkTimeout)
	defer cancel()
	if _, err := sess.eng.Call(ctx, "dlDataQue", fields); err != nil {
		oe := asOpError(err)
		_ = s.cfg.Registry.FailDownlink(id, oe.Code, oe.Message)
		sess.log.Warn("downlink not queued", "epEui", epEui, "queId", id, "err", err)
		return oe
	}
	sess.log.Info("downlink queued", "epEui", epEui, "queId", id, "acEui", acEui, "acQueId", acQue)
	return nil
}

// RevokeDownlink revokes a queued downlink at the base station that holds it.
func (s *Server) RevokeDownlink(ctx context.Context, acEui, epEui string, acQue int64) *engine.OpError {
	d, err := s.cfg.Registry.QueuedDownlink(acEui, epEui, acQue)
	if err != nil {
		return engine.Errorf(engine.EOPNOTSUPP, "No matching downlink data queued")
	}
	sess := s.session(d.BSEui)
	if sess == nil {
		_ = s.cfg.Registry.SetDownlinkState(d.ID, "revoked", nil)
		return nil // the base station is gone and with it its queue
	}
	ctx, cancel := context.WithTimeout(ctx, downlinkTimeout)
	defer cancel()
	op := sess.sch.Operations["dlDataRev"]
	if _, err := sess.eng.Call(ctx, "dlDataRev", sess.sch.Fit(op, schema.Init, map[string]any{"epEui": euiNum(epEui), "queId": uint64(d.ID)})); err != nil {
		return asOpError(err)
	}
	_ = s.cfg.Registry.SetDownlinkState(d.ID, "revoked", nil)
	sess.log.Info("downlink revoked", "epEui", epEui, "queId", d.ID)
	return nil
}

// QueryDLRxStatus asks a base station for the downlink reception status of an end-point,
// as dlRxStatQry. The answer comes later as dlRxStat and goes to the AC.
func (s *Server) QueryDLRxStatus(ctx context.Context, epEui, bsEui string) error {
	sess, oe := s.pickBS(epEui, bsEui)
	if oe != nil {
		return oe
	}
	op, ok := sess.sch.Operations["dlRxStatQry"]
	if !ok {
		return engine.Errorf(engine.EOPNOTSUPP, "dlRxStatQry not in BSSCI %s", sess.Version)
	}
	ctx, cancel := context.WithTimeout(ctx, downlinkTimeout)
	defer cancel()
	_, err := sess.eng.Call(ctx, "dlRxStatQry", sess.sch.Fit(op, schema.Init, map[string]any{"epEui": euiNum(epEui), "dlClass": "a"}))
	return err
}

// onDownlinkResult takes a dlDataRes of a base station and passes it to the AC.
func (sess *Session) onDownlinkResult(msg map[string]any) (map[string]any, *engine.OpError) {
	s := sess.srv
	id, _ := schema.AsInt64(msg["queId"])
	d, err := s.cfg.Registry.Downlink(id)
	if err != nil || d.BSEui != sess.BSEui {
		sess.log.Info("result of an unknown downlink", "queId", id)
		return map[string]any{}, nil
	}
	result, _ := msg["result"].(string)
	keep := map[string]any{"result": result}
	for _, k := range []string{"txTime", "dlClass", "packetCnt", "frameCnt", "startCnt"} {
		if v, ok := msg[k]; ok {
			keep[k] = v
		}
	}
	if result == "sent" {
		if _, ok := keep["dlClass"]; !ok {
			keep["dlClass"] = "a" // BSSCI 1.0 has class A only and no dlClass
		}
	}
	_ = s.cfg.Registry.SetDownlinkState(id, result, keep)
	d.State, d.Result = result, keep
	sess.log.Info("downlink result", "epEui", d.EPEui, "queId", id, "result", result)
	if s.cfg.Events != nil {
		s.cfg.Events.DownlinkResult(d)
	}
	return map[string]any{}, nil
}

// onDownlinkRx takes dlRxAck, dlRxStat and dlRxStcs of a base station and passes them to
// the AC that owns the end-point.
func (sess *Session) onDownlinkRx(command string, msg map[string]any) (map[string]any, *engine.OpError) {
	s := sess.srv
	eui, _ := euiText(msg["epEui"])
	ep, err := s.cfg.Registry.EndPoint(eui)
	if err != nil {
		return nil, engine.Errorf(engine.EOPNOTSUPP, "End Point unknown")
	}
	if ep.State != "attached" {
		return nil, engine.Errorf(engine.EOPNOTSUPP, "End Point not attached")
	}
	sess.log.Info("downlink reception report", "command", command, "epEui", eui)
	if s.cfg.Events != nil {
		s.cfg.Events.DownlinkRx(command, sess.BSEui, ep, msg)
	}
	return map[string]any{}, nil
}

// expireQueued ends the downlinks still queued at a base station that started a new
// session: the base station discarded them. The Application Centers get "expired".
func (s *Server) expireQueued(sess *Session) {
	list, err := s.cfg.Registry.QueuedAt(sess.BSEui)
	if err != nil {
		return
	}
	for _, d := range list {
		_ = s.cfg.Registry.SetDownlinkState(d.ID, "expired", map[string]any{"result": "expired"})
		d.State, d.Result = "expired", map[string]any{"result": "expired"}
		sess.log.Info("downlink expired, new session", "epEui", d.EPEui, "queId", d.ID)
		if s.cfg.Events != nil {
			s.cfg.Events.DownlinkResult(d)
		}
	}
}
