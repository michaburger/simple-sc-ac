package e2e

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/michaburger/simple-sc-ac/internal/ac/node"
	acstore "github.com/michaburger/simple-sc-ac/internal/ac/store"
	"github.com/michaburger/simple-sc-ac/internal/common/idt"
	"github.com/michaburger/simple-sc-ac/internal/sim/bs"
)

// events counts what the node passes to its outputs.
type events struct {
	mu     sync.Mutex
	fresh  []node.UplinkEvent
	copies []node.UplinkEvent
}

func (e *events) Uplink(ev node.UplinkEvent) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if ev.Duplicate {
		e.copies = append(e.copies, ev)
	} else {
		e.fresh = append(e.fresh, ev)
	}
}

func (e *events) EndPointChanged(string) {}

func (e *events) counts() (int, int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.fresh), len(e.copies)
}

func preAttached(eui idt.EUI64, sh idt.ShortAddr) acstore.EndPoint {
	return acstore.EndPoint{EUI: eui.String(), NwkKey: testKey, Class: "a", PreAttach: true, ShAddr: &sh}
}

// E2E-5, topology B: two Application Centers on one Service Center, each with its own
// end-points. Every uplink reaches its owner only.
func TestTopologyB(t *testing.T) {
	s := startSC(t)
	acs := []*ac{}
	for i, eui := range []idt.EUI64{0x02000000000000F1, 0x02000000000000F2} {
		a := startAC(t, s, enrollAC(t, s, eui, "lab"), eui)
		waitFor(t, "AC connected", func() bool { return a.client(t).Info().Connected })
		for k := 0; k < 10; k++ {
			ep := idt.EUI64(0x0200000000003000 + uint64(i*0x100+k))
			if regs, err := a.node.AddEndPoint(context.Background(), preAttached(ep, idt.ShortAddr(0x3000+i*0x100+k))); err != nil || regs[0].State != "registered" {
				t.Fatalf("registration %v %v", regs, err)
			}
		}
		acs = append(acs, a)
	}
	b := dialBS(t, s, 0x02000000000000B5)
	waitFor(t, "end-points propagated", func() bool { p, ok := b.Known("02-00-00-00-00-00-31-09"); return ok && p.ShAddr != 0 })
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		for k := 0; k < 10; k++ {
			wg.Add(1)
			go func(ep idt.EUI64) {
				defer wg.Done()
				sim := &bs.EndPoint{EUI: ep, NwkKey: mustKey(t)}
				for c := uint32(1); c <= 5; c++ {
					if err := b.Uplink(ctx, sim, c, []byte{byte(c)}, 5, -90); err != nil {
						t.Error(err)
					}
				}
			}(idt.EUI64(0x0200000000003000 + uint64(i*0x100+k)))
		}
	}
	wg.Wait()
	for i, a := range acs {
		waitFor(t, "50 uplinks at the AC", func() bool { u, _ := a.store.Uplinks("", 200); return len(u) == 50 })
		ups, _ := a.store.Uplinks("", 200)
		prefix := []string{"02-00-00-00-00-00-30-", "02-00-00-00-00-00-31-"}[i]
		for _, u := range ups {
			if !strings.HasPrefix(u.EPEui, prefix) {
				t.Fatalf("AC %d got an uplink of %s", i+1, u.EPEui)
			}
		}
	}
	time.Sleep(300 * time.Millisecond)
	for i, a := range acs {
		if u, _ := a.store.Uplinks("", 200); len(u) != 50 {
			t.Fatalf("AC %d: %d uplinks", i+1, len(u))
		}
		usage, _ := s.reg.UsageOf(a.eui.String(), 1)
		if len(usage) != 1 || usage[0].Counters["uplinks_delivered"] != 50 || usage[0].Active != 10 {
			t.Fatalf("usage of AC %d: %+v", i+1, usage)
		}
	}
}

// E2E-6, topology C: one Application Center on two Service Centers, the same end-point
// registered at both. An uplink both networks hear reaches the outputs once, with the
// receptions of both. A downlink goes to the Service Center that heard it last.
func TestTopologyC(t *testing.T) {
	s1 := startSCEUI(t, 0x02000000000000A1)
	s2 := startSCEUI(t, 0x02000000000000A2)
	acEUI := idt.EUI64(0x02000000000000F5)
	dir := enrollAC(t, s1, acEUI, "net1")
	enrollInto(t, s2, dir, acEUI, "net2")
	a := startAC(t, s1, dir, acEUI)
	if len(a.node.Clients()) != 2 {
		t.Fatalf("%d Service Centers", len(a.node.Clients()))
	}
	waitFor(t, "both Service Centers connected", func() bool {
		for _, c := range a.node.Clients() {
			if !c.Info().Connected {
				return false
			}
		}
		return true
	})
	ev := &events{}
	a.node.AddOutput(ev)
	ctx := context.Background()
	epEUI := idt.EUI64(0x0200000000004001)
	eui := epEUI.String()
	regs, err := a.node.AddEndPoint(ctx, preAttached(epEUI, 0x4001))
	if err != nil || len(regs) != 2 || regs[0].State != "registered" || regs[1].State != "registered" {
		t.Fatalf("registrations %+v %v", regs, err)
	}
	b1 := dialBS(t, s1, 0x02000000000000B1)
	b2 := dialBS(t, s2, 0x02000000000000B2)
	sim := &bs.EndPoint{EUI: epEUI, NwkKey: mustKey(t)}

	// heard by both networks at the same time: once, with both receptions
	_ = b1.Uplink(ctx, sim, 1, []byte{0x11}, 8, -85)
	_ = b2.Uplink(ctx, sim, 1, []byte{0x11}, 4, -95)
	waitFor(t, "merged uplink", func() bool { f, _ := ev.counts(); return f == 1 })
	time.Sleep(400 * time.Millisecond)
	if f, c := ev.counts(); f != 1 || c != 0 {
		t.Fatalf("outputs got %d uplinks and %d duplicates", f, c)
	}
	if n := len(ev.fresh[0].Msg["baseStations"].([]any)); n != 2 {
		t.Fatalf("%d receptions in the output", n)
	}
	ups, _ := a.store.Uplinks(eui, 10)
	if len(ups) != 1 || len(ups[0].Receptions) != 2 {
		t.Fatalf("stored %+v", ups)
	}

	// the second network is late: stored once, its reception added, a duplicate event
	_ = b1.Uplink(ctx, sim, 2, []byte{0x12}, 8, -85)
	time.Sleep(700 * time.Millisecond)
	_ = b2.Uplink(ctx, sim, 2, []byte{0x12}, 4, -95)
	waitFor(t, "late duplicate", func() bool { _, c := ev.counts(); return c == 1 })
	ups, _ = a.store.Uplinks(eui, 10)
	if len(ups) != 2 || len(ups[0].Receptions) != 2 {
		t.Fatalf("late reception not added: %+v", ups[0])
	}

	// only the second network hears the next one: the downlink goes there
	_ = b2.Uplink(ctx, sim, 3, []byte{0x13}, 4, -95)
	waitFor(t, "third uplink", func() bool { u, _ := a.store.Uplinks(eui, 10); return len(u) == 3 })
	d, err := a.node.QueueDownlink(ctx, eui, acstore.DownlinkRequest{UserData: []string{"AA"}, Presched: true})
	if err != nil || d.State != "queued" || d.SC != "net2" {
		t.Fatalf("downlink %+v %v", d, err)
	}
	if len(b2.Queued(eui)) != 1 || len(b1.Queued(eui)) != 0 {
		t.Fatal("downlink at the wrong network")
	}

	// a class b end-point is registered at one Service Center only
	sh := idt.ShortAddr(0x4002)
	regs, _ = a.node.AddEndPoint(ctx, acstore.EndPoint{EUI: "02-00-00-00-00-00-40-02", NwkKey: testKey, Class: "b", PreAttach: true, ShAddr: &sh})
	ok, refused := 0, 0
	for _, r := range regs {
		switch {
		case r.State == "registered":
			ok++
		case strings.Contains(r.Error, "one Service Center only"):
			refused++
		}
	}
	if ok != 1 || refused != 1 {
		t.Fatalf("class b registrations %+v", regs)
	}

	// removing a Service Center ends the connection and keeps its folder aside
	if err := a.node.RemoveServiceCenter("net1"); err != nil {
		t.Fatal(err)
	}
	if len(a.node.Clients()) != 1 {
		t.Fatalf("%d Service Centers after removal", len(a.node.Clients()))
	}
	waitFor(t, "SC 1 sees the AC go", func() bool { return len(s1.scaci.Connected()) == 0 })
	time.Sleep(1500 * time.Millisecond) // no reconnect
	if len(s1.scaci.Connected()) != 0 {
		t.Fatal("the removed Service Center was connected again")
	}
	if m, _ := filepath.Glob(filepath.Join(dir, "sc-removed", "net1-*", node.BundleFile)); len(m) != 1 {
		t.Fatalf("folder not moved: %v", m)
	}
	if regs, _ := a.store.Registrations(eui); len(regs) != 1 || regs[0].SC != "net2" {
		t.Fatalf("registrations %+v", regs)
	}
}
