package session

import (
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
