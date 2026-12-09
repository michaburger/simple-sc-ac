package session

import (
	"bytes"
	"math"
	"testing"
	"time"
)

func i64(v int64) *int64 { return &v }

func TestTake(t *testing.T) {
	peer := NewUUID()
	st := State{OwnUUID: NewUUID(), PeerUUID: peer, Version: "1.1.0", NextOwn: -5, LastPeer: 7, PeerSeen: true}
	cases := []struct {
		name string
		req  Request
		ok   bool
	}{
		{"match", Request{PeerUUID: peer, Version: "1.1.0", PeerOpID: i64(7), KnownOwnOpID: i64(-4)}, true},
		{"no op IDs", Request{PeerUUID: peer, Version: "1.1.0"}, true},
		{"other UUID", Request{PeerUUID: NewUUID(), Version: "1.1.0"}, false},
		{"other version", Request{PeerUUID: peer, Version: "1.0.0"}, false},
		{"peer ID unknown here", Request{PeerUUID: peer, Version: "1.1.0", PeerOpID: i64(8)}, false},
		{"own ID never used", Request{PeerUUID: peer, Version: "1.1.0", KnownOwnOpID: i64(-5)}, false},
	}
	for _, c := range cases {
		r := Retained{Retention: time.Hour}
		r.Keep("bs", st)
		if _, ok := r.Take("bs", c.req); ok != c.ok {
			t.Errorf("%s: resume %v, want %v", c.name, ok, c.ok)
		}
		if _, ok := r.Take("bs", c.req); ok {
			t.Errorf("%s: taken twice", c.name)
		}
	}
	off := Retained{Retention: -1}
	off.Keep("bs", st)
	if _, ok := off.Take("bs", Request{PeerUUID: peer, Version: "1.1.0"}); ok {
		t.Error("resume with retention off")
	}
}

func TestConnectFields(t *testing.T) {
	f, u := ConnectFields(nil, "snBsUuid", "snBsOpId", "snScOpId")
	if len(f) != 1 || len(u) != 16 {
		t.Fatalf("new session %v", f)
	}
	prev := &State{OwnUUID: u, NextOwn: 4, LastPeer: -3, PeerSeen: true}
	f, _ = ConnectFields(prev, "snBsUuid", "snBsOpId", "snScOpId")
	if f["snBsOpId"] != int64(3) || f["snScOpId"] != int64(-3) {
		t.Fatalf("resume %v", f)
	}
}

type memStore struct {
	rows map[string]State
	puts int
}

func (m *memStore) PutSession(peer string, st State, _ time.Time) error {
	m.rows[peer] = st
	m.puts++
	return nil
}

func (m *memStore) DeleteSession(peer string) error { delete(m.rows, peer); return nil }

// A retained session goes to the store at Keep, leaves it at Take, and comes back with
// Load after a restart. Expired and unusable entries are dropped.
func TestStoreAndLoad(t *testing.T) {
	peer := NewUUID()
	st := State{OwnUUID: NewUUID(), PeerUUID: peer, Version: "1.0.0", NextOwn: -5, LastPeer: 7, PeerSeen: true}
	ms := &memStore{rows: map[string]State{}}
	r := Retained{Retention: time.Hour, Store: ms}
	r.Keep("bs", st)
	if ms.puts != 1 || len(ms.rows) != 1 {
		t.Fatalf("store after Keep: %+v", ms)
	}

	// restart: a new Retained loads what the store has
	r2 := Retained{Retention: time.Hour, Store: ms}
	bad := st
	bad.OwnUUID = []byte{1, 2}
	wrapped := st
	wrapped.NextOwn = math.MinInt64
	n, dropped := r2.Load([]Stored{
		{Peer: "bs", State: ms.rows["bs"], Lost: time.Now()},
		{Peer: "old", State: st, Lost: time.Now().Add(-2 * time.Hour)},
		{Peer: "bad", State: bad, Lost: time.Now()},
		{Peer: "wrap", State: wrapped, Lost: time.Now()},
	})
	if n != 1 || len(dropped) != 3 {
		t.Fatalf("Load: %d loaded, dropped %v", n, dropped)
	}
	got, ok := r2.Take("bs", Request{PeerUUID: peer, Version: "1.0.0", PeerOpID: i64(7), KnownOwnOpID: i64(-4)})
	if !ok || got.NextOwn != -5 || !bytes.Equal(got.OwnUUID, st.OwnUUID) {
		t.Fatalf("resume after restart: %v %+v", ok, got)
	}
	if len(ms.rows) != 0 {
		t.Fatalf("store after Take: %v", ms.rows)
	}

	// with resume off nothing is loaded and the store is emptied
	ms.rows["bs"] = st
	off := Retained{Retention: -1, Store: ms}
	if n, _ := off.Load([]Stored{{Peer: "bs", State: st, Lost: time.Now()}}); n != 0 || len(ms.rows) != 0 {
		t.Fatalf("resume off: %d loaded, store %v", n, ms.rows)
	}
}
