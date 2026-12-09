package bssci

import (
	"context"
	"crypto/tls"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/michaburger/simple-sc-ac/internal/common/idt"
	"github.com/michaburger/simple-sc-ac/internal/proto/schema"
	"github.com/michaburger/simple-sc-ac/internal/proto/trace"
	"github.com/michaburger/simple-sc-ac/internal/proto/version"
	"github.com/michaburger/simple-sc-ac/internal/sc/registry"
	"github.com/michaburger/simple-sc-ac/internal/sim/bs"
)

// lastOut returns the operation ID of the newest message with this command the SC sent.
func lastOut(l *lab, command string) int64 {
	var id int64
	for _, r := range l.trace.Snapshot() {
		if r.Dir == trace.Out && r.Command == command {
			id, _ = schema.AsInt64(r.OpID)
		}
	}
	return id
}

// minOut returns the newest (lowest) SC operation ID in the trace.
func minOut(l *lab) int64 {
	var low int64
	for _, r := range l.trace.Snapshot() {
		if id, _ := schema.AsInt64(r.OpID); r.Dir == trace.Out && id < low {
			low = id
		}
	}
	return low
}

func countOut(l *lab, command string) int {
	n := 0
	for _, r := range l.trace.Snapshot() {
		if r.Dir == trace.Out && r.Command == command {
			n++
		}
	}
	return n
}

// restart stops the SC as at SIGTERM, waits until the lost sessions of the connected
// base stations are written, closes the registry, opens it again and starts a new server
// with the same configuration on the same address.
func restart(t *testing.T, l *lab, sessions int) {
	t.Helper()
	l.cancel()
	select {
	case <-l.served:
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return")
	}
	if list, _ := l.reg.RetainedSessions(Interface).List(); len(list) != sessions {
		t.Fatalf("%d retained sessions written, want %d", len(list), sessions)
	}
	if err := l.reg.Close(); err != nil {
		t.Fatal(err)
	}
	var err error
	l.reg, err = registry.Open(filepath.Join(l.dir, "sc.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := l.srv.cfg
	cfg.Registry = l.reg
	if l.srv, err = New(cfg); err != nil {
		t.Fatal(err)
	}
	var ln net.Listener
	waitFor(t, "address free again", func() bool { ln, err = net.Listen("tcp", l.addr); return err == nil })
	ctx, cancel := context.WithCancel(context.Background())
	l.cancel, l.served = cancel, make(chan struct{})
	t.Cleanup(cancel)
	go func() { _ = l.srv.Serve(ctx, tls.NewListener(ln, cfg.TLS)); close(l.served) }()
}

// E2E-7 on BSSCI: after a connection loss the base station resumes the session, keeps
// its state, and the operation IDs continue. A new session starts over.
func TestSessionResume(t *testing.T) {
	for _, ver := range []string{"1.1.0", "1.0.0"} {
		t.Run(ver, func(t *testing.T) {
			l := newLab(t, version.Follow, "accept")
			ctx := context.Background()
			for _, e := range []idt.EUI64{0x0200000000000001, 0x0200000000000002} {
				if err := l.reg.PutEndPoint(registry.EndPoint{EUI: e.String(), Class: "a", NwkKey: testKey, AttachCnt: -1, LastPacketCnt: -1}); err != nil {
					t.Fatal(err)
				}
			}
			b1, err := l.dial(0x02000000000000B1, ver)
			if err != nil {
				t.Fatal(err)
			}
			defer b1.Close()
			b2, err := l.dial(0x02000000000000B2, ver)
			if err != nil {
				t.Fatal(err)
			}
			defer b2.Close()
			ep1 := &bs.EndPoint{EUI: 0x0200000000000001, NwkKey: mustKey(t)}
			if _, err := b1.Attach(ctx, ep1, 9, -80); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "propagation to B2", func() bool { _, ok := b2.Known(ep1.EUI.String()); return ok })
			before := lastOut(l, "attPrp")

			// connection loss and resume: B2 keeps what it knew, IDs continue
			b2.Drop()
			waitFor(t, "SC sees B2 go", func() bool { return len(l.srv.Sessions()) == 1 })
			if err := b2.Reconnect(ctx, true); err != nil {
				t.Fatal(err)
			}
			if !b2.Resumed {
				t.Fatal("session not resumed")
			}
			if _, ok := b2.Known(ep1.EUI.String()); !ok {
				t.Fatal("state of the resumed session lost")
			}
			ep2 := &bs.EndPoint{EUI: 0x0200000000000002, NwkKey: mustKey(t)}
			if _, err := b1.Attach(ctx, ep2, 9, -80); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "propagation after resume", func() bool { _, ok := b2.Known(ep2.EUI.String()); return ok })
			if after := lastOut(l, "attPrp"); after >= before {
				t.Fatalf("SC operation ID %d after resume, %d before: not continued", after, before)
			}
			ep1.PacketCnt++
			if err := b2.Uplink(ctx, ep1, ep1.PacketCnt, []byte{1}, 5, -90); err != nil {
				t.Fatalf("uplink after resume: %v", err)
			}

			// SC restart: the base stations resume, nothing is sent again, IDs continue
			b1.Drop()
			waitFor(t, "SC sees B1 go", func() bool { return len(l.srv.Sessions()) == 1 })
			if err := b1.Reconnect(ctx, true); err != nil || !b1.Resumed {
				t.Fatalf("B1 resume before the restart: %v", err)
			}
			lowest, propagations := minOut(l), countOut(l, "attPrp")
			restart(t, l, 2)
			for _, b := range []*bs.BS{b1, b2} {
				<-b.Done()
				if err := b.Reconnect(ctx, true); err != nil {
					t.Fatal(err)
				}
				if !b.Resumed {
					t.Fatal("session not resumed after an SC restart")
				}
			}
			if list, _ := l.reg.RetainedSessions(Interface).List(); len(list) != 0 {
				t.Fatalf("retained sessions after the resume: %v", list)
			}
			time.Sleep(100 * time.Millisecond)
			if n := countOut(l, "attPrp"); n != propagations {
				t.Fatalf("%d attPrp after the restart: state sent again", n-propagations)
			}
			ep3EUI := idt.EUI64(0x0200000000000003)
			if err := l.reg.PutEndPoint(registry.EndPoint{EUI: ep3EUI.String(), Class: "a", NwkKey: testKey, AttachCnt: -1, LastPacketCnt: -1}); err != nil {
				t.Fatal(err)
			}
			ep3 := &bs.EndPoint{EUI: ep3EUI, NwkKey: mustKey(t)}
			if _, err := b1.Attach(ctx, ep3, 9, -80); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "propagation after the restart", func() bool { _, ok := b2.Known(ep3EUI.String()); return ok })
			if after := lastOut(l, "attPrp"); after >= lowest {
				t.Fatalf("SC operation ID %d after the restart, lowest before %d: not continued", after, lowest)
			}
			// one uplink heard by both base stations is stored once
			ep1.PacketCnt++
			for _, b := range []*bs.BS{b1, b2} {
				if err := b.Uplink(ctx, ep1, ep1.PacketCnt, []byte{2}, 5, -90); err != nil {
					t.Fatalf("uplink after the restart: %v", err)
				}
			}
			waitFor(t, "uplink stored", func() bool {
				u, _ := l.reg.Uplinks(ep1.EUI.String(), 10)
				return len(u) == 2
			})
			time.Sleep(400 * time.Millisecond) // past the dedup window
			if u, _ := l.reg.Uplinks(ep1.EUI.String(), 10); len(u) != 2 {
				t.Fatalf("%d uplinks, want 2 (one before, one after the restart)", len(u))
			}

			// a reconnect without resume is a new session: the SC sends everything again
			b2.Drop()
			waitFor(t, "SC sees B2 go", func() bool { return len(l.srv.Sessions()) == 1 })
			if err := b2.Reconnect(ctx, false); err != nil {
				t.Fatal(err)
			}
			if b2.Resumed {
				t.Fatal("resumed without asking")
			}
			waitFor(t, "state sync of the new session", func() bool {
				_, a := b2.Known(ep1.EUI.String())
				_, b := b2.Known(ep2.EUI.String())
				return a && b
			})

			// the session of a graceful disconnect is not kept
			if ver == "1.1.0" {
				_ = b2.Disconnect(ctx)
				waitFor(t, "SC sees B2 go", func() bool { return len(l.srv.Sessions()) == 1 })
				time.Sleep(50 * time.Millisecond)
				if err := b2.Reconnect(ctx, true); err != nil {
					t.Fatal(err)
				}
				if b2.Resumed {
					t.Fatal("resumed after a disconnect without snRetain")
				}
			}
		})
	}
}
