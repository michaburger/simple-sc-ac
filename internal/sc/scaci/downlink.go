package scaci

import (
	"context"

	"github.com/michaburger/simple-sc-ac/internal/common/idt"
	"github.com/michaburger/simple-sc-ac/internal/proto/engine"
	"github.com/michaburger/simple-sc-ac/internal/proto/schema"
	"github.com/michaburger/simple-sc-ac/internal/sc/registry"
)

// ownedEndPoint checks that the end-point of msg exists and belongs to the AC.
func (sess *session) ownedEndPoint(msg map[string]any) (string, *engine.OpError) {
	u, _ := schema.AsUint64(msg["epEui"])
	eui := idt.EUI64(u).String()
	ep, err := sess.srv.cfg.Registry.EndPoint(eui)
	if err != nil {
		return eui, engine.Errorf(engine.EOPNOTSUPP, "End Point unknown")
	}
	if ep.OwnerAC != sess.ACEui {
		return eui, engine.Errorf(engine.EPERM, "End Point not associated")
	}
	return eui, nil
}

// onDownlinkQueue forwards a dlDataQue to the BSSCI side. Requests refused here are kept
// in the registry with state failed, as the BSSCI side does with the ones it refuses.
func (sess *session) onDownlinkQueue(msg map[string]any) (map[string]any, *engine.OpError) {
	eui, oe := sess.ownedEndPoint(msg)
	if oe == nil && sess.srv.cfg.BSSCI == nil {
		oe = engine.Errorf(engine.EOPNOTSUPP, "No Base Station available for DL")
	}
	if oe != nil {
		que, _ := schema.AsInt64(msg["queId"])
		bs := ""
		if u, ok := schema.AsUint64(msg["bsEui"]); ok {
			bs = idt.EUI64(u).String()
		}
		_ = sess.srv.cfg.Registry.AddFailedDownlink(registry.Downlink{ACEui: sess.ACEui, ACQueID: que, EPEui: eui, BSEui: bs}, oe.Code, oe.Message)
		return nil, oe
	}
	if oe := sess.srv.cfg.BSSCI.QueueDownlink(context.Background(), sess.ACEui, eui, msg); oe != nil {
		return nil, oe
	}
	_ = sess.srv.cfg.Registry.Count(sess.ACEui, "downlinks_queued", 1)
	return map[string]any{}, nil
}

func (sess *session) onDownlinkRevoke(msg map[string]any) (map[string]any, *engine.OpError) {
	eui, oe := sess.ownedEndPoint(msg)
	if oe != nil {
		return nil, oe
	}
	if sess.srv.cfg.BSSCI == nil {
		return nil, engine.Errorf(engine.EOPNOTSUPP, "No matching downlink data queued")
	}
	que, _ := schema.AsInt64(msg["queId"])
	if oe := sess.srv.cfg.BSSCI.RevokeDownlink(context.Background(), sess.ACEui, eui, que); oe != nil {
		return nil, oe
	}
	return map[string]any{}, nil
}

// DownlinkResult is called by the BSSCI side with the result of a downlink. The AC gets
// its own queue ID back, and the base station that sent it.
func (s *Server) DownlinkResult(d registry.Downlink) {
	if d.State == "sent" {
		_ = s.cfg.Registry.Count(d.ACEui, "downlinks_sent", 1)
	}
	s.send(d.ACEui, "dlDataRes", func(sess *session) map[string]any {
		values := map[string]any{"epEui": euiNum(d.EPEui), "queId": uint64(d.ACQueID)}
		for k, v := range d.Result {
			values[k] = v
		}
		if d.State == "sent" {
			values["bsEui"] = euiNum(d.BSEui)
		}
		return sess.sch.Fit(sess.sch.Operations["dlDataRes"], schema.Init, values)
	})
}

// DownlinkRx is called by the BSSCI side with dlRxAck, dlRxStat or dlRxStcs. BSSCI gives
// no class with dlRxStat and no downlink packet counter for a class A acknowledgement:
// simple-sc fills class "a" and the packet counter of the downlink window the uplink
// acknowledges, packetCnt - 1.
func (s *Server) DownlinkRx(command, bsEui string, ep registry.EndPoint, msg map[string]any) {
	s.send(ep.OwnerAC, command, func(sess *session) map[string]any {
		values := make(map[string]any, len(msg))
		for k, v := range msg {
			values[k] = v
		}
		if _, ok := values["dlClass"]; !ok {
			values["dlClass"] = "a"
		}
		if command == "dlRxAck" {
			if _, ok := values["dlPacketCnt"]; !ok {
				if pc, ok := schema.AsUint64(msg["packetCnt"]); ok && pc > 0 {
					values["dlPacketCnt"] = pc - 1
				}
			}
		}
		return sess.sch.Fit(sess.sch.Operations[command], schema.Init, values)
	})
}
