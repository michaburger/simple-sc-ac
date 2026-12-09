package e2e

import (
	"context"
	"strings"
	"testing"
	"time"

	acstore "github.com/michaburger/simple-sc-ac/internal/ac/store"
	"github.com/michaburger/simple-sc-ac/internal/common/idt"
	"github.com/michaburger/simple-sc-ac/internal/proto/schema"
	"github.com/michaburger/simple-sc-ac/internal/proto/trace"
	"github.com/michaburger/simple-sc-ac/internal/sim/bs"
)

// restart stops the SC as at SIGTERM, waits until both servers returned, closes the
// registry and starts the SC again on the same folder and addresses.
func (s *sc) restart(t *testing.T) {
	t.Helper()
	s.stop()
	done := make(chan struct{})
	go func() { s.served.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return")
	}
	if err := s.reg.Close(); err != nil {
		t.Fatal(err)
	}
	s.run(t)
}

// lowestOut returns the newest (lowest) SC operation ID sent on connections whose name
// starts with prefix.
func lowestOut(s *sc, prefix string) int64 {
	var low int64
	for _, r := range s.trace.Snapshot() {
		if id, _ := schema.AsInt64(r.OpID); r.Dir == trace.Out && strings.HasPrefix(r.Conn, prefix) && id < low {
			low = id
		}
	}
	return low
}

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

	// SC restart: an uplink still in the deduplication window is stored at shutdown, the AC
	// and the base station resume, the uplink reaches the AC once after the restart
	ep.PacketCnt++
	if err := b.Uplink(ctx, ep, ep.PacketCnt, []byte{3}, 9, -80); err != nil {
		t.Fatal(err)
	}
	lowAC, lowBS := lowestOut(s, "scaci/"), lowestOut(s, "bssci/")
	s.restart(t)
	if list, _ := s.reg.RetainedSessions("scaci").List(); len(list) != 1 {
		t.Fatalf("retained SCACI sessions after the restart: %v", list)
	}
	waitFor(t, "AC sees the SC go", func() bool { return !a.client(t).Info().Connected })
	<-b.Done()
	if err := b.Reconnect(ctx, true); err != nil || !b.Resumed {
		t.Fatalf("base station resume after the SC restart: %v", err)
	}
	waitFor(t, "AC resumed after the SC restart", func() bool { i := a.client(t).Info(); return i.Connected && i.Resumed })
	waitFor(t, "uplink of the shutdown delivered", func() bool { u, _ := a.store.Uplinks(epEUI.String(), 10); return len(u) == 3 })
	ep.PacketCnt++
	if err := b.Uplink(ctx, ep, ep.PacketCnt, []byte{4}, 9, -80); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "uplink after the restart", func() bool { u, _ := a.store.Uplinks(epEUI.String(), 10); return len(u) == 4 })
	time.Sleep(500 * time.Millisecond)
	if u, _ := a.store.Uplinks(epEUI.String(), 10); len(u) != 4 {
		t.Fatalf("%d uplinks at the AC, want 4: lost or doubled", len(u))
	}
	if low := lowestOut(s, "scaci/"); low >= lowAC {
		t.Fatalf("SCACI operation ID %d after the restart, lowest before %d: not continued", low, lowAC)
	}
	if low := lowestOut(s, "bssci/"); low > lowBS {
		t.Fatalf("BSSCI operation ID %d after the restart, lowest before %d: went back", low, lowBS)
	}
	if list, _ := s.reg.RetainedSessions("scaci").List(); len(list) != 0 {
		t.Fatalf("retained SCACI sessions after the resume: %v", list)
	}

	// graceful disconnect: the SC does not keep the session
	a.client(t).Disconnect(ctx)
	waitFor(t, "AC back after disconnect", func() bool { i := a.client(t).Info(); return i.Connected && !i.Resumed })
	ep.PacketCnt++
	if err := b.Uplink(ctx, ep, ep.PacketCnt, []byte{5}, 9, -80); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "uplink in the new session", func() bool { u, _ := a.store.Uplinks(epEUI.String(), 10); return len(u) == 5 })
}
