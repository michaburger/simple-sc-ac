package bs

import (
	"context"
	"time"

	"github.com/michaburger/simple-sc-ac/internal/common/idt"
	"github.com/michaburger/simple-sc-ac/internal/proto/engine"
	"github.com/michaburger/simple-sc-ac/internal/proto/schema"
)

// Downlink is a downlink the SC queued at this base station.
type Downlink struct {
	EPEui     string
	QueID     uint64
	CntDepend bool
	PacketCnt []uint64 // with CntDepend, the uplink counter of each entry of UserData
	UserData  [][]byte
	Queued    time.Time
	SentData  []byte // what went out in the window, set when sent
	SentCnt   uint64 // packet counter of the window
}

func (b *BS) onQueue(msg map[string]any) (map[string]any, *engine.OpError) {
	if !b.cfg.Bidi {
		return nil, engine.Errorf(engine.EOPNOTSUPP, "Base Station has no class A support")
	}
	u, _ := schema.AsUint64(msg["epEui"])
	d := &Downlink{EPEui: idt.EUI64(u).String(), Queued: time.Now()}
	d.QueID, _ = schema.AsUint64(msg["queId"])
	d.CntDepend, _ = msg["cntDepend"].(bool)
	if list, ok := msg["userData"].([]any); ok {
		for _, v := range list {
			data, _ := schema.AsBytes(v)
			d.UserData = append(d.UserData, data)
		}
	}
	if list, ok := msg["packetCnt"].([]any); ok {
		for _, v := range list {
			n, _ := schema.AsUint64(v)
			d.PacketCnt = append(d.PacketCnt, n)
		}
	}
	if len(d.UserData) == 0 {
		return nil, engine.Errorf(engine.EOPNOTSUPP, "Base Station has no class B support")
	}
	if d.CntDepend && len(d.PacketCnt) != len(d.UserData) {
		return nil, engine.Errorf(engine.EINVAL, "packetCnt and userData differ in length")
	}
	b.mu.Lock()
	b.queue[d.EPEui] = append(b.queue[d.EPEui], d)
	b.mu.Unlock()
	return map[string]any{}, nil
}

func (b *BS) onRevoke(msg map[string]any) (map[string]any, *engine.OpError) {
	u, _ := schema.AsUint64(msg["epEui"])
	q, _ := schema.AsUint64(msg["queId"])
	ep := idt.EUI64(u).String()
	b.mu.Lock()
	defer b.mu.Unlock()
	for i, d := range b.queue[ep] {
		if d.QueID == q {
			b.queue[ep] = append(b.queue[ep][:i], b.queue[ep][i+1:]...)
			return map[string]any{}, nil
		}
	}
	return nil, engine.Errorf(engine.EOPNOTSUPP, "No matching downlink data queued")
}

// Queued returns the downlinks waiting for a window.
func (b *BS) Queued(ep string) []Downlink {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []Downlink
	for _, d := range b.queue[ep] {
		out = append(out, *d)
	}
	return out
}

// Sent returns the downlinks sent so far.
func (b *BS) Sent() []Downlink {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]Downlink(nil), b.sent...)
}

// window picks the first downlink of ep that fits the uplink counter: the next uplink
// then acknowledges it. A counter dependent downlink whose counters all lie behind
// expires. The base station picks before it forwards the uplink, so a window sends only
// what was queued before its uplink, and a downlink that the uplink itself releases
// waits for the next window. This keeps the tests deterministic. report sends the
// results after the uplink.
func (b *BS) window(ep *EndPoint, packetCnt uint32) (report func(context.Context)) {
	key := ep.EUI.String()
	var send *Downlink
	var gone []*Downlink
	b.mu.Lock()
	for i := 0; i < len(b.queue[key]); i++ {
		d := b.queue[key][i]
		data, ok, behind := d.pick(uint64(packetCnt))
		if behind {
			gone = append(gone, d)
			b.queue[key] = append(b.queue[key][:i], b.queue[key][i+1:]...)
			i--
			continue
		}
		if ok && send == nil {
			d.SentData, d.SentCnt = data, uint64(packetCnt)
			send = d
			b.queue[key] = append(b.queue[key][:i], b.queue[key][i+1:]...)
			b.sent = append(b.sent, *d)
			i--
		}
	}
	b.mu.Unlock()
	if send != nil {
		ep.ackNext = !ep.MissDL
	}
	return func(ctx context.Context) {
		for _, d := range gone {
			b.result(ctx, d, "expired", 0)
		}
		if send != nil {
			b.result(ctx, send, "sent", uint64(packetCnt))
		}
	}
}

// pick returns the payload for an uplink counter. behind is true when no entry can be
// sent any more.
func (d *Downlink) pick(cnt uint64) (data []byte, ok, behind bool) {
	if !d.CntDepend {
		return d.UserData[0], true, false
	}
	behind = true
	for i, c := range d.PacketCnt {
		if c == cnt {
			return d.UserData[i], true, false
		}
		if c > cnt {
			behind = false
		}
	}
	return nil, false, behind
}

func (b *BS) result(ctx context.Context, d *Downlink, result string, packetCnt uint64) {
	u, _ := idt.ParseEUI64(d.EPEui)
	values := map[string]any{"epEui": uint64(u), "queId": d.QueID, "result": result}
	if result == "sent" {
		values["txTime"] = uint64(time.Now().UnixNano())
		values["packetCnt"] = packetCnt
		values["dlClass"] = "a"
	}
	b.report(ctx, "dlDataRes", values)
}

// report sends an operation of the base station, if the session version defines it.
func (b *BS) report(ctx context.Context, command string, values map[string]any) {
	op, ok := b.sch.Operations[command]
	if !ok {
		return
	}
	_, _ = b.eng.Call(ctx, command, b.sch.Fit(op, schema.Init, values))
}

// expire answers downlinks that waited longer than DLExpiry with "expired".
func (b *BS) expire(eng *engine.Engine) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-eng.Done():
			return
		case <-t.C:
		}
		var old []*Downlink
		b.mu.Lock()
		for ep, list := range b.queue {
			keep := list[:0]
			for _, d := range list {
				if time.Since(d.Queued) > b.cfg.DLExpiry {
					old = append(old, d)
				} else {
					keep = append(keep, d)
				}
			}
			b.queue[ep] = keep
		}
		b.mu.Unlock()
		for _, d := range old {
			b.result(context.Background(), d, "expired", 0)
		}
	}
}
