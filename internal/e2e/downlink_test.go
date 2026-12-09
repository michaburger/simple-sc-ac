package e2e

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/michaburger/simple-sc-ac/internal/ac/node"
	acstore "github.com/michaburger/simple-sc-ac/internal/ac/store"
	"github.com/michaburger/simple-sc-ac/internal/common/idt"
	"github.com/michaburger/simple-sc-ac/internal/sim/bs"
)

func dlState(t *testing.T, a *ac, id int64) acstore.Downlink {
	t.Helper()
	d, err := a.store.Downlink(id)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// TestDownlinkClassA sends a class A downlink through simple-ac, simple-sc and a simulated
// base station, on BSSCI 1.1 and 1.0.
func TestDownlinkClassA(t *testing.T) {
	for i, ver := range []string{"1.1.0", "1.0.0"} {
		t.Run(ver, func(t *testing.T) {
			s := startSC(t)
			acEUI := idt.EUI64(0x02000000000000E1 + uint64(i))
			a := startAC(t, s, enrollAC(t, s, acEUI, "lab"), acEUI)
			waitFor(t, "AC connected", func() bool { return a.client(t).Info().Connected })
			epEUI := idt.EUI64(0x0200000000000010)
			eui := epEUI.String()
			ctx := context.Background()
			if _, err := a.node.AddEndPoint(ctx, acstore.EndPoint{EUI: eui, NwkKey: testKey, Class: "a"}); err != nil {
				t.Fatal(err)
			}

			// no uplink yet, so no base station to send through
			d, err := a.node.QueueDownlink(ctx, eui, acstore.DownlinkRequest{UserData: []string{"01"}, Presched: true})
			if err != nil || d.State != "failed" || d.Error == "" {
				t.Fatalf("downlink without a base station: %+v %v", d, err)
			}
			// the SC keeps the refused request, so it shows in its downlink list
			if sl, _ := s.reg.Downlinks(eui, 10); len(sl) != 1 || sl[0].State != "failed" || sl[0].ErrorCode != 95 || sl[0].ACQueID != d.ID || sl[0].Error == "" {
				t.Fatalf("refused downlink at the SC %+v", sl)
			}

			b := dialBSWith(t, s, 0x02000000000000B1, ver, 1500*time.Millisecond)
			ep := &bs.EndPoint{EUI: epEUI, NwkKey: mustKey(t)}
			if _, err := b.Attach(ctx, ep, 9, -80); err != nil {
				t.Fatal(err)
			}
			up := func() {
				t.Helper()
				ep.PacketCnt++
				if err := b.Uplink(ctx, ep, ep.PacketCnt, []byte{0x01}, 9, -80); err != nil {
					t.Fatal(err)
				}
			}
			up()
			waitFor(t, "first uplink at the AC", func() bool { u, _ := a.store.Uplinks(eui, 1); return len(u) == 1 })

			// prescheduled: queued at the base station at once, sent in the next window
			fmt := uint8(3)
			d, err = a.node.QueueDownlink(ctx, eui, acstore.DownlinkRequest{UserData: []string{"C0FFEE"}, Format: &fmt, Presched: true})
			if err != nil || d.State != "queued" || d.SC != "lab" {
				t.Fatalf("queue: %+v %v", d, err)
			}
			if q := b.Queued(eui); len(q) != 1 || string(q[0].UserData[0]) != "\xc0\xff\xee" {
				t.Fatalf("base station queue %+v", q)
			}
			if sl, _ := s.reg.Downlinks(eui, 10); len(sl) != 2 || sl[0].ACQueID != d.ID || sl[0].BSEui != "02-00-00-00-00-00-00-B1" || sl[0].State != "queued" {
				t.Fatalf("SC downlinks %+v", sl)
			}
			ep.DlOpen = true
			up() // window after packetCnt 2
			waitFor(t, "result sent at the AC", func() bool { return dlState(t, a, d.ID).State == "sent" })
			r := dlState(t, a, d.ID).Result
			if r["bsEui"] != "02-00-00-00-00-00-00-B1" || r["dlClass"] != "a" || r["packetCnt"] == nil || r["txTime"] == nil {
				t.Fatalf("result %+v", r)
			}
			if sent := b.Sent(); len(sent) != 1 || sent[0].SentCnt != 2 {
				t.Fatalf("sent %+v", sent)
			}

			// the next uplink acknowledges it: dlAck in the uplink, and dlRxAck on 1.1
			// (BSSCI 1.0 has none). The first one sets the state, the second changes nothing.
			ep.DlOpen = false
			up()
			if ver == "1.1.0" {
				waitFor(t, "dlRxAck at the AC", func() bool { l, _ := a.store.DLReports(eui, 10); return len(l) == 1 })
				l, _ := a.store.DLReports(eui, 10)
				if l[0].Command != "dlRxAck" || l[0].Report["dlClass"] != "a" || l[0].Report["dlPacketCnt"] == nil {
					t.Fatalf("dlRxAck %+v", l[0])
				}
			}
			waitFor(t, "uplink 3 at the AC", func() bool { u, _ := a.store.Uplinks(eui, 1); return len(u) == 1 && u[0].PacketCnt == 3 })
			if u, _ := a.store.Uplinks(eui, 1); u[0].DlAck == nil || !*u[0].DlAck || u[0].DlOpen == nil || *u[0].DlOpen {
				t.Fatalf("uplink flags %+v", u[0])
			}
			// the AC stores the uplink before it applies dlAck: wait for the state
			waitFor(t, "acknowledgement at the AC", func() bool { return dlState(t, a, d.ID).State == "acknowledged" })
			acked := dlState(t, a, d.ID)
			if acked.Ack == nil || acked.Ack.PacketCnt != 3 {
				t.Fatalf("acknowledgement %+v %+v", acked, acked.Ack)
			}
			time.Sleep(200 * time.Millisecond)
			if again := dlState(t, a, d.ID); again.UpdatedNs != acked.UpdatedNs || *again.Ack != *acked.Ack {
				t.Fatalf("state changed twice: %+v then %+v", acked.Ack, again.Ack)
			}

			// revoke a queued downlink
			d2, _ := a.node.QueueDownlink(ctx, eui, acstore.DownlinkRequest{UserData: []string{"02"}, Presched: true})
			if err := a.node.RevokeDownlink(ctx, eui, d2.ID); err != nil {
				t.Fatal(err)
			}
			if q := b.Queued(eui); len(q) != 0 || dlState(t, a, d2.ID).State != "revoked" {
				t.Fatalf("after revoke: queue %+v, state %s", q, dlState(t, a, d2.ID).State)
			}
			if err := a.node.RevokeDownlink(ctx, eui, d2.ID); !errors.Is(err, node.ErrInvalidDownlink) {
				t.Fatalf("second revoke: %v", err)
			}

			// counter dependent: the entry for the counter of the window goes out
			next := uint64(ep.PacketCnt + 1)
			d3, err := a.node.QueueDownlink(ctx, eui, acstore.DownlinkRequest{UserData: []string{"A1", "A2"}, PacketCnt: []uint64{next, next + 1}, Presched: true})
			if err != nil || d3.State != "queued" {
				t.Fatalf("counter dependent: %+v %v", d3, err)
			}
			ep.DlOpen = true
			up()
			waitFor(t, "counter dependent downlink sent", func() bool { return dlState(t, a, d3.ID).State == "sent" })
			if sent := b.Sent(); string(sent[len(sent)-1].SentData) != "\xa1" {
				t.Fatalf("sent %x", sent[len(sent)-1].SentData)
			}

			// held in the AC until the next uplink that opens a window. The SC holds an uplink
			// for its dedup window but passes a downlink result on at once: wait until the
			// uplink before is at the AC, or it would release d4 one window early.
			waitFor(t, "uplink of the last window at the AC", func() bool {
				u, _ := a.store.Uplinks(eui, 1)
				return len(u) == 1 && u[0].PacketCnt == int64(ep.PacketCnt)
			})
			d4, err := a.node.QueueDownlink(ctx, eui, acstore.DownlinkRequest{UserData: []string{"B0"}})
			if err != nil || d4.State != "held" {
				t.Fatalf("held: %+v %v", d4, err)
			}
			up()
			waitFor(t, "held downlink queued", func() bool { return dlState(t, a, d4.ID).State == "queued" })
			waitFor(t, "counter dependent downlink acknowledged", func() bool { return dlState(t, a, d3.ID).State == "acknowledged" })
			ep.MissDL = true // the end-point misses d4: the next uplink has dlAck false
			up()
			waitFor(t, "held downlink sent", func() bool { return dlState(t, a, d4.ID).State == "sent" })
			ep.MissDL = false

			// a counter that lies behind expires in the next window
			d5, _ := a.node.QueueDownlink(ctx, eui, acstore.DownlinkRequest{UserData: []string{"C1"}, PacketCnt: []uint64{1}, Presched: true})
			up()
			waitFor(t, "counter behind expired", func() bool { return dlState(t, a, d5.ID).State == "expired" })
			waitFor(t, "missed downlink unacknowledged", func() bool { return dlState(t, a, d4.ID).State == "unacknowledged" })

			// no window within the expiry time
			ep.DlOpen = false
			d6, _ := a.node.QueueDownlink(ctx, eui, acstore.DownlinkRequest{UserData: []string{"C2"}, Presched: true})
			waitFor(t, "expired after the time limit", func() bool { return dlState(t, a, d6.ID).State == "expired" })

			// DL RX status query from the SC side, answered with the next uplink
			if err := s.bssci.QueryDLRxStatus(ctx, eui, ""); err != nil {
				t.Fatal(err)
			}
			up()
			waitFor(t, "dlRxStat at the AC", func() bool {
				l, _ := a.store.DLReports(eui, 10)
				return len(l) > 0 && l[0].Command == "dlRxStat"
			})
			l, _ := a.store.DLReports(eui, 1)
			if l[0].Report["dlClass"] != "a" || l[0].Report["dlRxSnr"] == nil {
				t.Fatalf("dlRxStat %+v", l[0])
			}

			// an attach in between: the first uplink of the new session has the counter
			// that would acknowledge the old downlink, and dlAck true, but no match
			ep.DlOpen = true
			d7, _ := a.node.QueueDownlink(ctx, eui, acstore.DownlinkRequest{UserData: []string{"D7"}, Presched: true})
			up()
			waitFor(t, "downlink before the attach sent", func() bool { return dlState(t, a, d7.ID).State == "sent" })
			window, _ := dlState(t, a, d7.ID).Result["packetCnt"].(float64)
			// the downlink can be sent before the uplink of its window reaches the AC
			waitFor(t, "uplink before the attach at the AC", func() bool {
				st, _ := a.store.StateOf(eui)
				return st.LastPacketCnt == int64(window)
			})
			ep.DlOpen = false
			if _, err := b.Attach(ctx, ep, 9, -80); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "attach at the AC", func() bool {
				st, _ := a.store.StateOf(eui)
				return st.AttachCnt != nil && *st.AttachCnt == 2 && st.LastPacketCnt == -1
			})
			ep.PacketCnt = uint32(window)
			up()
			waitFor(t, "first uplink of the new session", func() bool {
				u, _ := a.store.Uplinks(eui, 1)
				return len(u) == 1 && u[0].PacketCnt == int64(window)+1 && u[0].DlAck != nil && *u[0].DlAck
			})
			if ver == "1.1.0" {
				waitFor(t, "its dlRxAck", func() bool {
					l, _ := a.store.DLReports(eui, 1)
					return len(l) == 1 && l[0].Command == "dlRxAck" && l[0].Report["dlPacketCnt"] == window
				})
			}
			time.Sleep(200 * time.Millisecond)
			if d := dlState(t, a, d7.ID); d.State != "sent" {
				t.Fatalf("downlink of the old session: %s %+v", d.State, d.Ack)
			}

			// an empty payload is stored with a note and not decoded
			ep.PacketCnt++
			if err := b.Uplink(ctx, ep, ep.PacketCnt, nil, 9, -80); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "empty uplink at the AC", func() bool {
				u, _ := a.store.Uplinks(eui, 1)
				return len(u) == 1 && u[0].PacketCnt == int64(ep.PacketCnt)
			})
			if u, _ := a.store.Uplinks(eui, 1); u[0].Note != "empty payload" || u[0].DecodeError != "" || u[0].Payload != "" {
				t.Fatalf("empty uplink %+v", u[0])
			}
		})
	}
}
