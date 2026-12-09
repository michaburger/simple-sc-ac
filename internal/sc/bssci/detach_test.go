package bssci

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/michaburger/simple-sc-ac/internal/common/idt"
	"github.com/michaburger/simple-sc-ac/internal/proto/engine"
	"github.com/michaburger/simple-sc-ac/internal/proto/trace"
	"github.com/michaburger/simple-sc-ac/internal/proto/version"
	"github.com/michaburger/simple-sc-ac/internal/sc/registry"
	"github.com/michaburger/simple-sc-ac/internal/sim/bs"
)

// events counts what the BSSCI side reports.
type events struct {
	mu       sync.Mutex
	detached []DetachInfo
	uplinks  []registry.Uplink
}

func (e *events) Uplink(u registry.Uplink) {
	e.mu.Lock()
	e.uplinks = append(e.uplinks, u)
	e.mu.Unlock()
}
func (e *events) Attached(registry.EndPoint, AttachInfo) {}
func (e *events) Detached(_ string, d DetachInfo) {
	e.mu.Lock()
	e.detached = append(e.detached, d)
	e.mu.Unlock()
}
func (e *events) DownlinkResult(registry.Downlink)                             {}
func (e *events) DownlinkRx(string, string, registry.EndPoint, map[string]any) {}

func (e *events) detaches() []DetachInfo {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]DetachInfo(nil), e.detached...)
}

func (e *events) uplinkCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.uplinks)
}

// twoBS starts a lab with two base stations of a version and an end-point attached over
// the air through the first one.
func twoBS(t *testing.T, ver string) (*lab, *events, *bs.BS, *bs.BS, *bs.EndPoint) {
	t.Helper()
	ev := &events{}
	l := newLabWith(t, version.Follow, "accept", ev)
	if _, ok := l.set.Get(Interface, ver); !ok {
		t.Skip("schema", ver, "not loaded")
	}
	epEUI := idt.EUI64(0x0200000000000021)
	if err := l.reg.PutEndPoint(registry.EndPoint{EUI: epEUI.String(), Class: "a", NwkKey: testKey, AttachCnt: -1, LastPacketCnt: -1}); err != nil {
		t.Fatal(err)
	}
	b1, err := l.dial(0x02000000000000B1, ver)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b1.Close)
	b2, err := l.dial(0x02000000000000B2, ver)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b2.Close)
	ep := &bs.EndPoint{EUI: epEUI, NwkKey: mustKey(t)}
	if _, err := b1.Attach(context.Background(), ep, 10, -80); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "attach propagated", func() bool {
		ok, _ := l.reg.AttachedAt(epEUI.String(), b2EUI.String())
		return ok
	})
	return l, ev, b1, b2, ep
}

const (
	b1EUI = idt.EUI64(0x02000000000000B1)
	b2EUI = idt.EUI64(0x02000000000000B2)
)

func (l *lab) state(eui idt.EUI64) registry.EndPoint {
	l.t.Helper()
	e, err := l.reg.EndPoint(eui.String())
	if err != nil {
		l.t.Fatal(err)
	}
	return e
}

// D-60: two base stations hear the same detach. One gets detRsp, the other EINPROGRESS,
// the registry changes once, on detCmp of the first. A repeated detach of the detached
// end-point is answered with detRsp again and changes nothing.
func TestDetachTwoBaseStations(t *testing.T) {
	for _, ver := range []string{"1.1.0", "1.0.0"} {
		t.Run(ver, func(t *testing.T) {
			l, ev, b1, b2, ep := twoBS(t, ver)
			ctx := context.Background()
			ep.PacketCnt = 5
			var second error
			err := b1.DetachCheck(ctx, ep, 10, -80, func() *engine.OpError {
				if s := l.state(ep.EUI).State; s != "attached" {
					t.Errorf("state %s after detRsp, before detCmp", s)
				}
				second = b2.Detach(ctx, ep, 3, -110) // the same detach, heard by the second base station
				if s := l.state(ep.EUI).State; s != "attached" {
					t.Errorf("state %s after the second det", s)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if !isCode(second, engine.EINPROGRESS) {
				t.Fatalf("second base station: %v, want EINPROGRESS", second)
			}
			waitFor(t, "detach on detCmp", func() bool { return l.state(ep.EUI).State == "detached" })
			waitFor(t, "detPrp to the second base station", func() bool { p, _ := b2.Known(ep.EUI.String()); return p.Detached })
			// a late copy of the same detach is still refused, not answered as a repeat
			if err := b2.Detach(ctx, ep, 3, -110); !isCode(err, engine.EINPROGRESS) {
				t.Fatalf("late copy: %v", err)
			}

			// repeated detach: the end-point missed the Detach Accept and sends a new one
			ep.PacketCnt = 6
			if err := b1.Detach(ctx, ep, 10, -80); err != nil {
				t.Fatalf("repeated detach: %v", err)
			}
			time.Sleep(100 * time.Millisecond)
			if d := ev.detaches(); len(d) != 1 || d[0].BSEui != b1EUI.String() || d[0].PacketCnt != 5 {
				t.Fatalf("detach reported %+v, want once from the first base station", d)
			}
			if s := l.state(ep.EUI).State; s != "detached" {
				t.Fatalf("state %s", s)
			}
			rsp := 0
			for _, r := range l.trace.Snapshot() {
				if r.Dir == trace.Out && r.Command == "detRsp" {
					rsp++
				}
			}
			if rsp != 2 { // the first detach and the repeated one
				t.Fatalf("%d detRsp", rsp)
			}
		})
	}
}

// When the claiming base station does not complete the detach, the end-point stays
// attached and the next copy may be handled by another base station.
func TestDetachNotCompleted(t *testing.T) {
	l, ev, b1, b2, ep := twoBS(t, "1.1.0")
	ctx := context.Background()
	ep.PacketCnt = 3
	err := b1.DetachCheck(ctx, ep, 10, -80, func() *engine.OpError {
		return engine.Errorf(engine.ETIMEDOUT, "Pending detachment request timed out")
	})
	if !isCode(err, engine.ETIMEDOUT) {
		t.Fatalf("refused detCmp: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	if s := l.state(ep.EUI).State; s != "attached" || len(ev.detaches()) != 0 {
		t.Fatalf("state %s, %d detaches", s, len(ev.detaches()))
	}
	if err := b2.Detach(ctx, ep, 3, -110); err != nil {
		t.Fatalf("detach through the second base station: %v", err)
	}
	waitFor(t, "detach", func() bool { return l.state(ep.EUI).State == "detached" })
}

// D-60, R3: uplinks of a detached or unknown end-point are counted once per uplink.
func TestDroppedUplinksCounted(t *testing.T) {
	l, _, b1, b2, ep := twoBS(t, "1.1.0")
	ctx := context.Background()
	ep.PacketCnt = 2
	if err := b1.Detach(ctx, ep, 10, -80); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "detach", func() bool { return l.state(ep.EUI).State == "detached" })
	for _, b := range []*bs.BS{b1, b2} { // one uplink heard by both base stations
		if err := b.Uplink(ctx, ep, 3, []byte{1}, 10, -80); err != nil {
			t.Fatal(err)
		}
	}
	if err := b1.Uplink(ctx, ep, 4, []byte{1}, 10, -80); err != nil {
		t.Fatal(err)
	}
	if n := l.state(ep.EUI).DroppedDetached; n != 2 {
		t.Fatalf("uplinksDroppedDetached %d, want 2", n)
	}
	other := &bs.EndPoint{EUI: 0x02000000000000FF, NwkKey: mustKey(t)}
	_ = b1.Uplink(ctx, other, 1, []byte{1}, 10, -80)
	_ = b2.Uplink(ctx, other, 1, []byte{1}, 10, -80)
	if n := l.srv.DroppedUnknown(); n != 1 {
		t.Fatalf("dropped unknown %d, want 1", n)
	}
}

// D-64: a class Z end-point restarts its packet counter. The SC drops the uplinks as
// replays and counts them, until the administrator resets the counter; then the old
// counter is accepted and every base station got attPrp again.
func TestPacketCounterReset(t *testing.T) {
	ev := &events{}
	l := newLabWith(t, version.Follow, "accept", ev)
	eui := idt.EUI64(0x0200000000000031)
	sh := idt.ShortAddr(0x1234)
	if err := l.reg.PutEndPoint(registry.EndPoint{EUI: eui.String(), Class: "z", NwkKey: testKey, ShAddr: &sh, PreAttach: true, AttachCnt: -1, LastPacketCnt: -1}); err != nil {
		t.Fatal(err)
	}
	b1, err := l.dial(b1EUI, "1.1.0")
	if err != nil {
		t.Fatal(err)
	}
	defer b1.Close()
	b2, err := l.dial(b2EUI, "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	defer b2.Close()
	waitFor(t, "attPrp at both", func() bool {
		a, _ := l.reg.AttachedAt(eui.String(), b1EUI.String())
		b, _ := l.reg.AttachedAt(eui.String(), b2EUI.String())
		return a && b
	})
	attPrp1 := l.state(eui).AttPrpAt
	if attPrp1 == 0 || l.state(eui).LastUplinkAt != 0 {
		t.Fatalf("diagnostics before the first uplink %+v", l.state(eui))
	}
	ctx := context.Background()
	ep := &bs.EndPoint{EUI: eui, NwkKey: mustKey(t)}
	if err := b1.Uplink(ctx, ep, 40, []byte{1}, 10, -80); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "uplink 40", func() bool { return l.state(eui).LastPacketCnt == 40 })
	if l.state(eui).LastUplinkAt <= attPrp1 {
		t.Fatal("lastUplinkAt not set")
	}
	// the device restarted: counter 3, heard by both base stations, dropped and counted once
	_ = b1.Uplink(ctx, ep, 3, []byte{2}, 10, -80)
	_ = b2.Uplink(ctx, ep, 3, []byte{2}, 3, -110)
	time.Sleep(400 * time.Millisecond)
	if e := l.state(eui); e.DroppedReplay != 1 || e.LastPacketCnt != 40 || ev.uplinkCount() != 1 {
		t.Fatalf("after the replay: %+v, %d uplinks", e, ev.uplinkCount())
	}
	prp := func() int {
		n := 0
		for _, r := range l.trace.Snapshot() {
			if r.Dir == trace.Out && r.Command == "attPrp" {
				n++
			}
		}
		return n
	}
	before := prp()
	e, err := l.srv.ResetPacketCounter(eui.String())
	if err != nil || e.LastPacketCnt != -1 {
		t.Fatalf("reset: %+v %v", e, err)
	}
	waitFor(t, "attPrp again to both base stations", func() bool { return prp() == before+2 })
	if err := b1.Uplink(ctx, ep, 4, []byte{3}, 10, -80); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "old counter accepted after the reset", func() bool { return l.state(eui).LastPacketCnt == 4 })
	if _, err := l.srv.ResetPacketCounter("02-00-00-00-00-00-00-99"); err == nil {
		t.Fatal("reset of an unknown end-point")
	}
}

// D-61, D-62: a downlink for a base station that does not hold the attachment of the
// end-point is refused with EOPNOTSUPP, not forwarded, and listed as failed.
func TestDownlinkBaseStationWithoutEndPoint(t *testing.T) {
	l, _, b1, b2, ep := twoBS(t, "1.1.0")
	ctx := context.Background()
	eui := ep.EUI.String()
	queue := func(bs idt.EUI64, que uint64) *engine.OpError {
		return l.srv.QueueDownlink(ctx, "02-00-00-00-00-00-00-E1", eui, map[string]any{
			"epEui": uint64(ep.EUI), "queId": que, "userData": []any{[]byte{0xAB}}, "cntDepend": false, "bsEui": uint64(bs),
		})
	}
	if oe := queue(b2EUI, 1); oe != nil {
		t.Fatalf("base station with the attachment: %v", oe)
	}
	// the second base station no longer holds the end-point (e.g. its attPrp failed)
	_ = l.reg.Unpropagated(eui, b2EUI.String())
	oe := queue(b2EUI, 2)
	if oe == nil || oe.Code != engine.EOPNOTSUPP || oe.Message != "No Base Station available for DL" {
		t.Fatalf("refusal %v", oe)
	}
	if q := b2.Queued(eui); len(q) != 1 {
		t.Fatalf("forwarded anyway: %+v", q)
	}
	// an end-point that is registered but not attached
	other := idt.EUI64(0x0200000000000022)
	_ = l.reg.PutEndPoint(registry.EndPoint{EUI: other.String(), Class: "c", NwkKey: testKey, AttachCnt: -1, LastPacketCnt: -1})
	if oe := l.srv.QueueDownlink(ctx, "02-00-00-00-00-00-00-E1", other.String(), map[string]any{
		"epEui": uint64(other), "queId": uint64(3), "userData": []any{[]byte{1}}, "cntDepend": false, "bsEui": uint64(b1EUI), "presched": true,
	}); oe == nil || oe.Code != engine.EOPNOTSUPP {
		t.Fatalf("not attached end-point: %v", oe)
	}
	if q := b1.Queued(other.String()); len(q) != 0 {
		t.Fatalf("forwarded %+v", q)
	}
	list, _ := l.reg.Downlinks("", 10)
	failed := 0
	for _, d := range list {
		if d.State == "failed" {
			failed++
			if d.ErrorCode != engine.EOPNOTSUPP || d.Error == "" || (d.ACQueID != 2 && d.ACQueID != 3) {
				t.Fatalf("failed downlink %+v", d)
			}
		}
	}
	if failed != 2 || len(list) != 3 {
		t.Fatalf("downlinks %+v", list)
	}
}

// E23: closing a session from the SC sends no error message to the base station.
func TestCleanCloseSendsNoError(t *testing.T) {
	l := newLab(t, version.Follow, "accept")
	b, err := l.dial(b1EUI, "1.1.0")
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "connected", func() bool { s, _ := l.reg.BaseStation(b1EUI.String()); return s.Connected })
	l.srv.CloseSession(b1EUI.String())
	select {
	case <-b.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("session not closed")
	}
	for _, r := range l.trace.Snapshot() {
		if r.Dir == trace.Out && r.Command == "error" {
			t.Fatalf("error sent on a clean close: %+v", r)
		}
	}
}
