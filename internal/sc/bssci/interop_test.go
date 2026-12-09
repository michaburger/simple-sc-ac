package bssci

import (
	"context"
	"testing"
	"time"

	"github.com/michaburger/simple-sc-ac/internal/common/idt"
	"github.com/michaburger/simple-sc-ac/internal/proto/engine"
	"github.com/michaburger/simple-sc-ac/internal/proto/version"
	"github.com/michaburger/simple-sc-ac/internal/sc/registry"
	"github.com/michaburger/simple-sc-ac/internal/sim/bs"
)

// With offer-highest, a 1.0 base station that refuses the offered 1.1 with an error
// (95 here, as some base stations send) gets 1.0 on its next connect, instead of 1.1 again
// in a loop. A 1.1 base station still gets 1.1.
func TestOfferHighestRefusalFallback(t *testing.T) {
	l := newLab(t, version.OfferHighest, "accept")
	if len(l.set.Versions(Interface)) < 2 {
		t.Skip("needs BSSCI 1.0 and 1.1")
	}
	eui := idt.EUI64(0x02000000000000D4)
	refuse95 := func(c *bs.Config) { c.RefuseCode = engine.EOPNOTSUPP }
	if _, err := l.dialWith(eui, "1.0.0", refuse95); !isCode(err, engine.EOPNOTSUPP) {
		t.Fatalf("first connect: %v, want the refusal of 1.1", err)
	}
	waitFor(t, "refusal remembered", func() bool { return l.srv.mem.HasRefused(eui.String(), version.MustParse("1.1.0")) })
	b, err := l.dialWith(eui, "1.0.0", refuse95)
	if err != nil {
		t.Fatalf("second connect: %v", err)
	}
	defer b.Close()
	if b.Session != "1.0.0" {
		t.Fatalf("second connect on %s, want 1.0.0", b.Session)
	}
	waitFor(t, "connected", func() bool { s, _ := l.reg.BaseStation(eui.String()); return s.Connected && s.Version == "1.0.0" })

	b11, err := l.dial(0x02000000000000D5, "1.1.0")
	if err != nil {
		t.Fatal(err)
	}
	defer b11.Close()
	if b11.Session != "1.1.0" {
		t.Fatalf("1.1 base station on %s", b11.Session)
	}
	// the refusal of one base station does not change the offer to another
	if _, err := l.dial(0x02000000000000D6, "1.0.0"); !isCode(err, engine.EPROTONOSUPPORT) {
		t.Fatalf("other 1.0 base station: %v, want the offer of 1.1 first", err)
	}
}

// A base station that reports the same eqSnr in the last 20 receptions of at least
// three end-points is flagged. A differing value clears the flag.
func TestEqSnrConstant(t *testing.T) {
	for _, ver := range []string{"1.0.0", "1.1.0"} {
		t.Run(ver, func(t *testing.T) {
			l := newLab(t, version.Follow, "accept")
			if _, ok := l.set.Get(Interface, ver); !ok {
				t.Skip("schema", ver, "not loaded")
			}
			const bsEUI = idt.EUI64(0x02000000000000E1)
			fixed := 19.782
			b, err := l.dialWith(bsEUI, ver, func(c *bs.Config) { c.EqSnr = &fixed })
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			var eps []*bs.EndPoint
			for i := 0; i < 3; i++ {
				e := idt.EUI64(0x0200000000000031 + uint64(i))
				if err := l.reg.PutEndPoint(registry.EndPoint{EUI: e.String(), Class: "a", NwkKey: testKey, AttachCnt: -1, LastPacketCnt: -1}); err != nil {
					t.Fatal(err)
				}
				ep := &bs.EndPoint{EUI: e, NwkKey: mustKey(t)}
				if _, err := b.Attach(ctx, ep, float64(5+i), -90); err != nil {
					t.Fatal(err)
				}
				eps = append(eps, ep)
			}
			for _, ep := range eps {
				waitFor(t, "attached", func() bool { e, _ := l.reg.EndPoint(ep.EUI.String()); return e.State == "attached" })
			}
			for i := 1; i < eqSnrWindow-len(eps); i++ {
				if l.srv.EqSnrConstant(bsEUI.String()) {
					t.Fatalf("flagged after %d receptions", len(eps)+i-1)
				}
				ep := eps[i%len(eps)]
				if err := b.Uplink(ctx, ep, uint32(i), []byte{byte(i)}, float64(i), -100+float64(i)); err != nil {
					t.Fatal(err)
				}
			}
			if l.srv.EqSnrConstant(bsEUI.String()) {
				t.Fatal("flagged before the window is full")
			}
			if err := b.Uplink(ctx, eps[0], 100, []byte{1}, 3, -95); err != nil {
				t.Fatal(err)
			}
			if !l.srv.EqSnrConstant(bsEUI.String()) {
				t.Fatal("not flagged after 20 receptions of 3 end-points with the same eqSnr")
			}
			// the value is stored unchanged
			waitFor(t, "uplink stored", func() bool {
				u, _ := l.reg.Uplinks(eps[0].EUI.String(), 1)
				return len(u) == 1 && u[0].PacketCnt == 100
			})
			u, _ := l.reg.Uplinks(eps[0].EUI.String(), 1)
			if got := num(u[0].Receptions[0].Extra["eqSnr"]); got != fixed {
				t.Fatalf("stored eqSnr %v, want %v", got, fixed)
			}

			// after a firmware update the base station reports real values
			b.Close()
			waitFor(t, "disconnected", func() bool { return len(l.srv.Sessions()) == 0 })
			other := 7.25
			b, err = l.dialWith(bsEUI, ver, func(c *bs.Config) { c.EqSnr = &other })
			if err != nil {
				t.Fatal(err)
			}
			defer b.Close()
			if err := b.Uplink(ctx, eps[1], 200, []byte{2}, 3, -95); err != nil {
				t.Fatal(err)
			}
			if l.srv.EqSnrConstant(bsEUI.String()) {
				t.Fatal("flag not cleared by a differing eqSnr")
			}
		})
	}
}

// The detection itself: one end-point alone does not flag, the WARN is due once per hour.
func TestQualityObserve(t *testing.T) {
	q := newQuality()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 2*eqSnrWindow; i++ {
		if set, _ := q.observe("bs", "ep1", 19.782, now); set {
			t.Fatal("flagged with a single end-point")
		}
	}
	feed := func(v float64) (sets, clears int) {
		for i := 0; i < eqSnrWindow; i++ {
			set, cleared := q.observe("bs", []string{"ep1", "ep2", "ep3"}[i%3], v, now)
			if set {
				sets++
			}
			if cleared {
				clears++
			}
		}
		return
	}
	if sets, _ := feed(19.782); sets != 1 || !q.constant("bs") {
		t.Fatalf("sets %d, constant %v", sets, q.constant("bs"))
	}
	if _, clears := feed(1); clears != 1 {
		t.Fatalf("clears %d", clears)
	}
	if !q.constant("bs") {
		t.Fatal("a new constant value is flagged again")
	}
	now = now.Add(30 * time.Minute)
	if _, clears := feed(2); clears != 1 || !q.constant("bs") {
		t.Fatal("flag not set again")
	}
	if q.constant("other") {
		t.Fatal("unknown base station flagged")
	}
}

// Two base stations hear the same attach. The first completes it, the copy of the
// second arrives after that and gets EINPROGRESS, not EPERM. A replay still gets EPERM.
func TestAttachCopyAfterCompletion(t *testing.T) {
	for _, ver := range []string{"1.0.0", "1.1.0"} {
		t.Run(ver, func(t *testing.T) {
			l, _, b1, b2, ep := twoBS(t, ver) // attached through b1, attach counter 1
			ctx := context.Background()
			same := func() *bs.EndPoint { c := *ep; c.AttachCnt--; return &c }
			if _, err := b2.Attach(ctx, same(), 3, -110); !isCode(err, engine.EINPROGRESS) {
				t.Fatalf("copy from the second base station: %v, want EINPROGRESS", err)
			}
			if _, err := b1.Attach(ctx, same(), 10, -80); !isCode(err, engine.EPERM) {
				t.Fatalf("same counter again from the first base station: %v, want EPERM", err)
			}
			old := *ep
			old.AttachCnt -= 2
			if _, err := b2.Attach(ctx, &old, 3, -110); !isCode(err, engine.EPERM) {
				t.Fatalf("older counter: %v, want EPERM", err)
			}
			// after the claim window the same counter is a replay
			l.srv.mu.Lock()
			c := l.srv.attaches[ep.EUI.String()]
			c.until = time.Now().Add(-time.Millisecond)
			l.srv.attaches[ep.EUI.String()] = c
			l.srv.mu.Unlock()
			if _, err := b2.Attach(ctx, same(), 3, -110); !isCode(err, engine.EPERM) {
				t.Fatalf("same counter after the window: %v, want EPERM", err)
			}
			if st := l.state(ep.EUI); st.State != "attached" || st.AttachCnt != 1 {
				t.Fatalf("end-point changed: %+v", st)
			}
			// a new attach through the second base station works
			if _, err := b2.Attach(ctx, ep, 3, -110); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "new attach", func() bool { return l.state(ep.EUI).AttachCnt == 2 })
		})
	}
}
