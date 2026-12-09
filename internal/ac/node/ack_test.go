package node

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/michaburger/simple-sc-ac/internal/ac/store"
)

const testEP = "02-00-00-00-00-00-00-31"

func newTestNode(t *testing.T) (*Node, *store.Store) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "ac.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	n, err := New(Config{DataDir: dir, Store: st, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	return n, st
}

func addTestEP(t *testing.T, n *Node, eui, class string) {
	t.Helper()
	if _, err := n.AddEndPoint(context.Background(), store.EndPoint{EUI: eui, NwkKey: "000102030405060708090A0B0C0D0E0F", Class: class}); err != nil {
		t.Fatal(err)
	}
}

// rx is one reception at the current time, so that the same packet counter in a new
// session is not taken for a duplicate.
func rx() []any { return rxAt(time.Now()) }

func rxAt(t time.Time) []any {
	return []any{map[string]any{"bsEui": uint64(0x02000000000000B1), "rxTime": uint64(t.UnixNano()), "snr": 9.0, "rssi": -80.0}}
}

func uplink(n *Node, cnt int64, dlAck bool, data []byte) { uplinkAt(n, cnt, dlAck, data, time.Now()) }

func uplinkAt(n *Node, cnt int64, dlAck bool, data []byte, t time.Time) {
	n.Uplink("lab", map[string]any{"epEui": uint64(0x0200000000000031), "packetCnt": uint64(cnt), "userData": data, "baseStations": rxAt(t),
		"dlOpen": false, "responseExp": false, "dlAck": dlAck})
}

// sentDownlink stores a downlink as the Service Center reports it sent in the window
// after the uplink with packet counter cnt.
func sentDownlink(t *testing.T, st *store.Store, cnt int64) int64 {
	t.Helper()
	id, err := st.AddDownlink(testEP, "queued", store.DownlinkRequest{UserData: []string{"01"}}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetDownlink(id, "sent", "lab", map[string]any{"result": "sent", "dlClass": "a", "packetCnt": cnt}, ""); err != nil {
		t.Fatal(err)
	}
	return id
}

func dlRxAck(n *Node, dlCnt int64) {
	n.Downlink("lab", "dlRxAck", map[string]any{"epEui": uint64(0x0200000000000031), "dlClass": "a", "dlPacketCnt": uint64(dlCnt)})
}

func wantState(t *testing.T, st *store.Store, id int64, state, by string, ulCnt int64) {
	t.Helper()
	d, err := st.Downlink(id)
	if err != nil {
		t.Fatal(err)
	}
	if d.State != state {
		t.Fatalf("downlink %d: state %s, want %s", id, d.State, state)
	}
	if by == "" {
		if d.Ack != nil {
			t.Fatalf("downlink %d: ack %+v", id, d.Ack)
		}
		return
	}
	if d.Ack == nil || d.Ack.By != by || d.Ack.PacketCnt != ulCnt || d.Ack.ReceivedNs == 0 {
		t.Fatalf("downlink %d: ack %+v, want by %s at %d", id, d.Ack, by, ulCnt)
	}
}

func TestDownlinkAcknowledgement(t *testing.T) {
	n, st := newTestNode(t)
	addTestEP(t, n, testEP, "a")
	uplink(n, 1, false, []byte{1})

	// the next uplink carries dlAck: acknowledged, a later dlRxAck changes nothing
	d1 := sentDownlink(t, st, 1)
	uplink(n, 2, true, []byte{1})
	wantState(t, st, d1, "acknowledged", "dlAck", 2)
	dlRxAck(n, 1)
	wantState(t, st, d1, "acknowledged", "dlAck", 2)

	// dlRxAck first, then the flag (false here): the first one decides
	d2 := sentDownlink(t, st, 2)
	dlRxAck(n, 2)
	wantState(t, st, d2, "acknowledged", "dlRxAck", 3)
	uplink(n, 3, false, []byte{1})
	wantState(t, st, d2, "acknowledged", "dlRxAck", 3)
	if r, _ := st.DLReports(testEP, 10); len(r) != 2 {
		t.Fatalf("both dlRxAck are kept as reports: %+v", r)
	}

	// dlAck false: unacknowledged
	d3 := sentDownlink(t, st, 3)
	uplink(n, 4, false, []byte{1})
	wantState(t, st, d3, "unacknowledged", "dlAck", 4)

	// dlAck without a downlink in the window before changes nothing
	uplink(n, 5, true, []byte{1})

	// an over-the-air attach in between: the old downlink is not acknowledged by the
	// uplink of the new session with the same counter
	d4 := sentDownlink(t, st, 5)
	n.EndPointStatus("lab", map[string]any{"epEui": uint64(0x0200000000000031), "epStatus": "attached", "attachCnt": uint64(2)})
	s, _ := st.StateOf(testEP)
	if s.LastPacketCnt != -1 || s.AttachCnt == nil || *s.AttachCnt != 2 || s.SessionNs == 0 {
		t.Fatalf("after attach: %+v", s)
	}
	for c := int64(0); c <= 6; c++ {
		uplink(n, c, true, []byte{1})
	}
	wantState(t, st, d4, "sent", "", 0)
	if ups, _ := st.Uplinks(testEP, 100); len(ups) != 12 {
		t.Fatalf("the counters of the new session are new uplinks: %d stored", len(ups))
	}
	if s, _ := st.StateOf(testEP); s.LastPacketCnt != 6 {
		t.Fatalf("after uplinks: %+v", s)
	}

	// the new session works as before
	d5 := sentDownlink(t, st, 6)
	uplink(n, 7, true, []byte{1})
	wantState(t, st, d5, "acknowledged", "dlAck", 7)

	// a packet counter that goes down without an attach event also starts a new session
	// (minutes later: the same counter within a minute is a duplicate)
	d6 := sentDownlink(t, st, 7)
	before, _ := st.StateOf(testEP)
	later := time.Now().Add(5 * time.Minute)
	for c := int64(1); c <= 8; c++ {
		uplinkAt(n, c, true, []byte{1}, later.Add(time.Duration(c)*time.Second))
	}
	wantState(t, st, d6, "sent", "", 0)
	if s, _ := st.StateOf(testEP); s.SessionNs <= before.SessionNs {
		t.Fatalf("no new session: %+v", s)
	}
}

func TestUplinkFlagsAndNotes(t *testing.T) {
	n, st := newTestNode(t)
	addTestEP(t, n, testEP, "a")
	// a blueprint that does not exist: decoding would store a decodeError
	if err := st.SetEndPointBlueprint(testEP, "70ABC5C1F000A999"); err != nil {
		t.Fatal(err)
	}
	n.Uplink("lab", map[string]any{"epEui": uint64(0x0200000000000031), "packetCnt": uint64(1), "userData": []byte{}, "baseStations": rx(),
		"dlOpen": false, "responseExp": true, "dlAck": true, "duplicate": false})
	ups, _ := st.Uplinks(testEP, 1)
	u := ups[0]
	if u.DlOpen == nil || *u.DlOpen || u.ResponseExp == nil || !*u.ResponseExp || u.DlAck == nil || !*u.DlAck || u.Duplicate == nil || *u.Duplicate {
		t.Fatalf("flags %+v", u)
	}
	if u.Note != store.NoteEmpty || u.DecodeError != "" || u.Values != nil {
		t.Fatalf("empty payload %+v", u)
	}
	uplink(n, 2, false, []byte{1})
	if ups, _ := st.Uplinks(testEP, 1); ups[0].Duplicate != nil || ups[0].Note != "" || !strings.Contains(ups[0].DecodeError, "not found") {
		t.Fatalf("uplink without duplicate %+v", ups[0])
	}

	// detach reported first, then the empty detach message
	n.EndPointStatus("lab", map[string]any{"epEui": uint64(0x0200000000000031), "epStatus": "detached", "attachCnt": uint64(1), "packetCnt": uint64(3)})
	uplink(n, 3, false, nil)
	if ups, _ := st.Uplinks(testEP, 1); ups[0].Note != store.NoteDetach || ups[0].DecodeError != "" {
		t.Fatalf("detach %+v", ups[0])
	}
	// the empty message first, then the detach
	n.EndPointStatus("lab", map[string]any{"epEui": uint64(0x0200000000000031), "epStatus": "attached", "attachCnt": uint64(2)})
	uplink(n, 0, false, nil)
	if ups, _ := st.Uplinks(testEP, 1); ups[0].Note != store.NoteEmpty {
		t.Fatalf("before detach %+v", ups[0])
	}
	n.EndPointStatus("lab", map[string]any{"epEui": uint64(0x0200000000000031), "epStatus": "detached", "attachCnt": uint64(2), "packetCnt": uint64(0)})
	if ups, _ := st.Uplinks(testEP, 1); ups[0].Note != store.NoteDetach {
		t.Fatalf("after detach %+v", ups[0])
	}
	if s, _ := st.StateOf(testEP); s.AttachCnt == nil || *s.AttachCnt != 2 || s.Status != "detached" {
		t.Fatalf("state %+v", s)
	}
}

func TestDownlinkChecks(t *testing.T) {
	n, _ := newTestNode(t)
	ctx := context.Background()
	addTestEP(t, n, "02-00-00-00-00-00-00-41", "z")
	addTestEP(t, n, "02-00-00-00-00-00-00-42", "c")
	addTestEP(t, n, "02-00-00-00-00-00-00-43", "a")

	if _, err := n.QueueDownlink(ctx, "02-00-00-00-00-00-00-41", store.DownlinkRequest{UserData: []string{"01"}}); !errors.Is(err, ErrInvalidDownlink) {
		t.Fatalf("class z: %v", err)
	}
	d, err := n.QueueDownlink(ctx, "02-00-00-00-00-00-00-42", store.DownlinkRequest{UserData: []string{"01"}})
	if err != nil || d.Warning != WarnClassA || d.DlClass != "a" || d.State != "held" {
		t.Fatalf("class c: %+v %v", d, err)
	}
	d, err = n.QueueDownlink(ctx, "02-00-00-00-00-00-00-43", store.DownlinkRequest{UserData: []string{strings.Repeat("AB", 200)}})
	if err != nil || d.Warning != "" {
		t.Fatalf("200 bytes: %+v %v", d, err)
	}
	if _, err := n.QueueDownlink(ctx, "02-00-00-00-00-00-00-43", store.DownlinkRequest{UserData: []string{strings.Repeat("AB", 201)}}); !errors.Is(err, ErrDownlinkTooLarge) {
		t.Fatalf("201 bytes: %v", err)
	}
}
