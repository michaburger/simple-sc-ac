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

func checkDownlink(req store.DownlinkRequest) error {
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
		if _, err := hex.DecodeString(d); err != nil {
			return fmt.Errorf("%w: userData[%d] is not hex", ErrInvalidDownlink, i)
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
func (n *Node) QueueDownlink(ctx context.Context, eui string, req store.DownlinkRequest) (store.Downlink, error) {
	if _, err := n.cfg.Store.EndPoint(eui); err != nil {
		return store.Downlink{}, err
	}
	if err := checkDownlink(req); err != nil {
		return store.Downlink{}, err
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
	id, err := n.cfg.Store.AddDownlink(eui, state, req)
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
// downlink window, through the Service Center of that uplink.
func (n *Node) release(sc, eui string) {
	d, err := n.cfg.Store.HeldDownlink(eui)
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
