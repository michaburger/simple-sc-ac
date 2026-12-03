package bssci

import (
	"context"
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
