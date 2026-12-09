package node

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/michaburger/simple-sc-ac/internal/ac/scclient"
	"github.com/michaburger/simple-sc-ac/internal/ac/store"
	"github.com/michaburger/simple-sc-ac/internal/common/idt"
	"github.com/michaburger/simple-sc-ac/internal/proto/schema"
)

// ErrInvalidDownlink marks a downlink request that cannot be sent as it is.
var ErrInvalidDownlink = errors.New("invalid downlink")

// ErrNoServiceCenter is returned when no connected Service Center has the end-point.
var ErrNoServiceCenter = errors.New("no connected Service Center with this end-point registered")

// ErrDownlinkTooLarge marks user data above the size limit (Config.DLMaxBytes).
var ErrDownlinkTooLarge = errors.New("downlink too large")

// WarnClassA is the warning of a downlink for a class b or c end-point: this version
// delivers it as class A data.
const WarnClassA = "class B/C delivery is not supported in this version; sent as class A after the next uplink with dlOpen"

// checkDownlink checks a request for an end-point of the given class, with user data of
// at most maxBytes per entry.
func checkDownlink(req store.DownlinkRequest, class string, maxBytes int) error {
	if class == "z" {
		return fmt.Errorf("%w: a class z end-point has no downlink", ErrInvalidDownlink)
	}
	if len(req.UserData) == 0 {
		return fmt.Errorf("%w: userData is empty", ErrInvalidDownlink)
	}
	if len(req.PacketCnt) == 0 && len(req.UserData) != 1 {
		return fmt.Errorf("%w: several userData entries need one packetCnt each", ErrInvalidDownlink)
	}
	if len(req.PacketCnt) > 0 && len(req.PacketCnt) != len(req.UserData) {
		return fmt.Errorf("%w: packetCnt has %d entries, userData %d", ErrInvalidDownlink, len(req.PacketCnt), len(req.UserData))
	}
	for i, d := range req.UserData {
		b, err := hex.DecodeString(d)
		if err != nil {
			return fmt.Errorf("%w: userData[%d] is not hex", ErrInvalidDownlink, i)
		}
		if len(b) > maxBytes {
			return fmt.Errorf("%w: userData[%d] has %d bytes, the limit is %d", ErrDownlinkTooLarge, i, len(b), maxBytes)
		}
	}
	if req.BSEui != "" {
		if _, err := idt.ParseEUI64(req.BSEui); err != nil {
			return fmt.Errorf("%w: bsEui: %v", ErrInvalidDownlink, err)
		}
	}
	return nil
}

// downlinkValues returns the fields of SCACI dlDataQue for a downlink.
func downlinkValues(eui string, id int64, req store.DownlinkRequest) map[string]any {
	e, _ := idt.ParseEUI64(eui)
	data := make([]any, len(req.UserData))
	for i, d := range req.UserData {
		data[i], _ = hex.DecodeString(d)
	}
	v := map[string]any{"epEui": uint64(e), "queId": uint64(id), "cntDepend": len(req.PacketCnt) > 0, "userData": data}
	if len(req.PacketCnt) > 0 {
		cnt := make([]any, len(req.PacketCnt))
		for i, c := range req.PacketCnt {
			cnt[i] = c
		}
		v["packetCnt"] = cnt
	}
	if req.Format != nil {
		v["format"] = uint64(*req.Format)
	}
	if req.Prio != nil {
		v["prio"] = *req.Prio
	}
	if req.BSEui != "" {
		b, _ := idt.ParseEUI64(req.BSEui)
		v["bsEui"] = uint64(b)
	}
	for k, on := range map[string]bool{"responseExp": req.ResponseExp, "responsePrio": req.ResponsePrio, "dlWindReq": req.DlWindReq, "expOnly": req.ExpOnly} {
		if on {
			v[k] = true
		}
	}
	return v
}

// pickClient returns the Service Center for a downlink: the requested one, else the one
// of the last uplink, else the first connected one where the end-point is registered.
func (n *Node) pickClient(eui, want string) (*scclient.Client, error) {
	usable := func(name string) *scclient.Client {
		if c, ok := n.Client(name); ok && c.Info().Connected {
			return c
		}
		return nil
	}
	if want != "" {
		if c := usable(want); c != nil {
			return c, nil
		}
		return nil, fmt.Errorf("%w: %s", ErrNoServiceCenter, want)
	}
	if st, err := n.cfg.Store.StateOf(eui); err == nil && st.LastSC != "" {
		if c := usable(st.LastSC); c != nil {
			return c, nil
		}
	}
	regs, _ := n.cfg.Store.Registrations(eui)
	for _, r := range regs {
		if r.State != "registered" {
			continue
		}
		if c := usable(r.SC); c != nil {
			return c, nil
		}
	}
	return nil, ErrNoServiceCenter
}

// QueueDownlink takes a downlink for an end-point. With Presched it goes to the Service
// Center at once, otherwise the AC holds it until the next uplink that opens a window.
// Downlinks always go out as class A data (SCACI userData); for a class b or c end-point
// the downlink carries WarnClassA.
func (n *Node) QueueDownlink(ctx context.Context, eui string, req store.DownlinkRequest) (store.Downlink, error) {
	ep, err := n.cfg.Store.EndPoint(eui)
	if err != nil {
		return store.Downlink{}, err
	}
	if err := checkDownlink(req, ep.Class, n.cfg.DLMaxBytes); err != nil {
		return store.Downlink{}, err
	}
	warning := ""
	if ep.Class == "b" || ep.Class == "c" {
		warning = WarnClassA
	}
	state := "held"
	var c *scclient.Client
	if req.Presched {
		var err error
		if c, err = n.pickClient(eui, req.SC); err != nil {
			return store.Downlink{}, err
		}
		state = "pending"
	}
	id, err := n.cfg.Store.AddDownlink(eui, state, req, warning)
	if err != nil {
		return store.Downlink{}, err
	}
	if c != nil {
		_ = n.send(ctx, c, eui, id, req)
	} else {
		n.cfg.Log.Info("downlink held until the next downlink window", "epEui", eui, "queId", id)
	}
	return n.cfg.Store.Downlink(id)
}

// send queues a stored downlink at a Service Center and records the outcome.
func (n *Node) send(ctx context.Context, c *scclient.Client, eui string, id int64, req store.DownlinkRequest) error {
	if err := c.QueueDownlink(ctx, downlinkValues(eui, id, req)); err != nil {
		_ = n.cfg.Store.SetDownlink(id, "failed", c.Name(), nil, err.Error())
		n.cfg.Log.Warn("downlink not queued", "sc", c.Name(), "epEui", eui, "queId", id, "err", err)
		return err
	}
	_ = n.cfg.Store.SetDownlink(id, "queued", c.Name(), nil, "")
	n.cfg.Log.Info("downlink queued", "sc", c.Name(), "epEui", eui, "queId", id)
	return nil
}

// release sends the oldest held downlink of an end-point after an uplink that opened a
// downlink window, through the Service Center of that uplink. Only a downlink that was
// held when the uplink arrived (at, Unix ns) goes: a later one waits for the next window.
func (n *Node) release(sc, eui string, at int64) {
	d, err := n.cfg.Store.ClaimHeldDownlink(eui, at)
	if err != nil {
		return
	}
	want := d.Request.SC
	if want == "" {
		want = sc
	}
	c, err := n.pickClient(eui, want)
	if err != nil {
		_ = n.cfg.Store.SetDownlink(d.ID, "failed", "", nil, err.Error())
		return
	}
	_ = n.send(context.Background(), c, eui, d.ID, d.Request)
}

// RevokeDownlink takes back a downlink that was not sent yet.
func (n *Node) RevokeDownlink(ctx context.Context, eui string, id int64) error {
	d, err := n.cfg.Store.Downlink(id)
	if err != nil || d.EPEui != eui {
		return store.ErrNotFound
	}
	switch d.State {
	case "held":
	case "queued":
		c, ok := n.Client(d.SC)
		if !ok {
			return ErrNoServiceCenter
		}
		if err := c.RevokeDownlink(ctx, eui, id); err != nil {
			return err
		}
	default:
		return fmt.Errorf("%w: downlink %d is %s", ErrInvalidDownlink, id, d.State)
	}
	n.cfg.Log.Info("downlink revoked", "epEui", eui, "queId", id)
	return n.cfg.Store.SetDownlink(id, "revoked", "", nil, "")
}

// plain turns the fields of a message into JSON-friendly values, EUIs as text.
func plain(msg map[string]any) map[string]any {
	out := make(map[string]any, len(msg))
	for k, v := range msg {
		switch k {
		case "command", "opId":
		case "epEui", "bsEui":
			out[k] = euiText(v)
		default:
			out[k] = v
		}
	}
	return out
}

// Downlink handles the downlink operations a Service Center sends: the result of a
// downlink, and DL RX acknowledge, status and statistics.
func (n *Node) Downlink(sc, command string, msg map[string]any) {
	eui := euiText(msg["epEui"])
	if command != "dlDataRes" {
		if err := n.cfg.Store.AddDLReport(store.DLReport{EPEui: eui, SC: sc, Command: command, Report: plain(msg)}); err != nil {
			n.cfg.Log.Error("downlink report not stored", "epEui", eui, "err", err)
		}
		n.cfg.Log.Info("downlink report", "sc", sc, "command", command, "epEui", eui)
		if class, _ := msg["dlClass"].(string); command == "dlRxAck" && class == "a" {
			if cnt, ok := schema.AsInt64(msg["dlPacketCnt"]); ok {
				n.acknowledge(eui, cnt, true, "dlRxAck", cnt+1)
			}
		}
		return
	}
	id, _ := schema.AsInt64(msg["queId"])
	d, err := n.cfg.Store.Downlink(id)
	if err != nil || d.EPEui != eui {
		n.cfg.Log.Warn("result of an unknown downlink", "sc", sc, "epEui", eui, "queId", id)
		return
	}
	result, _ := msg["result"].(string)
	fields := plain(msg)
	delete(fields, "epEui")
	delete(fields, "queId")
	_ = n.cfg.Store.SetDownlink(id, result, "", fields, "")
	n.cfg.Log.Info("downlink result", "sc", sc, "epEui", eui, "queId", id, "result", result)
}

// acknowledge sets the state of the class A downlink sent in the window after the
// uplink with packet counter dlCnt, in the current session of the end-point: acked
// gives acknowledged, otherwise unacknowledged. by is dlAck or dlRxAck, ulCnt the
// packet counter of the acknowledging uplink. Only the first acknowledgement of a
// downlink sets its state; without a matching downlink nothing changes (e.g. the first
// uplink after an attach acknowledges the attach).
func (n *Node) acknowledge(eui string, dlCnt int64, acked bool, by string, ulCnt int64) {
	if dlCnt < 0 {
		return
	}
	st, _ := n.cfg.Store.StateOf(eui)
	d, err := n.cfg.Store.SentDownlink(eui, dlCnt, st.SessionNs)
	if err != nil {
		return
	}
	ok, err := n.cfg.Store.AckDownlink(d.ID, acked, by, ulCnt)
	if err != nil {
		n.cfg.Log.Warn("acknowledgement not stored", "epEui", eui, "queId", d.ID, "err", err)
		return
	}
	if ok {
		n.cfg.Log.Info("downlink acknowledgement", "epEui", eui, "queId", d.ID, "acknowledged", acked, "by", by, "packetCnt", ulCnt)
	}
}
