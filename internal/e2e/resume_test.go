package e2e

import (
	"context"
	"testing"

	acstore "github.com/michaburger/simple-sc-ac/internal/ac/store"
	"github.com/michaburger/simple-sc-ac/internal/common/idt"
	"github.com/michaburger/simple-sc-ac/internal/sim/bs"
)

// E2E-7 on SCACI: after a connection loss the AC resumes the session and both sides go on
// with their operation IDs. After a graceful disconnect the next session is a new one.
func TestSCACIResume(t *testing.T) {
	ctx := context.Background()
	s := startSC(t)
	acEUI := idt.EUI64(0x02000000000000C7)
	a := startAC(t, s, enrollAC(t, s, acEUI, "lab"), acEUI)
	waitFor(t, "AC connected", func() bool { return a.client(t).Info().Connected })
	if a.client(t).Info().Resumed {
		t.Fatal("first session resumed")
	}
	epEUI := idt.EUI64(0x0200000000000007)
	if _, err := a.node.AddEndPoint(ctx, acstore.EndPoint{EUI: epEUI.String(), NwkKey: testKey, Class: "a"}); err != nil {
		t.Fatal(err)
	}
	b := dialBS(t, s, 0x02000000000000B7)
	ep := &bs.EndPoint{EUI: epEUI, NwkKey: mustKey(t)}
	if _, err := b.Attach(ctx, ep, 9, -80); err != nil {
		t.Fatal(err)
	}
	ep.PacketCnt++
	if err := b.Uplink(ctx, ep, ep.PacketCnt, []byte{1}, 9, -80); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "uplink at the AC", func() bool { u, _ := a.store.Uplinks(epEUI.String(), 10); return len(u) == 1 })

	// connection loss: the SC ends the connection without a discon
	s.scaci.CloseSession(acEUI.String())
	waitFor(t, "AC back", func() bool { i := a.client(t).Info(); return i.Connected && i.Resumed })
	ep.PacketCnt++
	if err := b.Uplink(ctx, ep, ep.PacketCnt, []byte{2}, 9, -80); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "uplink after resume", func() bool { u, _ := a.store.Uplinks(epEUI.String(), 10); return len(u) == 2 })
	if st, err := a.client(t).Status(ctx); err != nil || st["message"] != "ok" || len(st["baseStations"].([]any)) != 1 {
		t.Fatalf("status after resume %v %v", st, err)
	}

	// graceful disconnect: the SC does not keep the session
	a.client(t).Disconnect(ctx)
	waitFor(t, "AC back after disconnect", func() bool { i := a.client(t).Info(); return i.Connected && !i.Resumed })
	ep.PacketCnt++
	if err := b.Uplink(ctx, ep, ep.PacketCnt, []byte{3}, 9, -80); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "uplink in the new session", func() bool { u, _ := a.store.Uplinks(epEUI.String(), 10); return len(u) == 3 })
}
