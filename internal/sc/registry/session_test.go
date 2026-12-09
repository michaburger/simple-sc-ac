package registry

import (
	"bytes"
	"path/filepath"
	"testing"
	"time"

	"github.com/michaburger/simple-sc-ac/internal/proto/session"
)

// Retained sessions survive closing and opening the registry, per interface.
func TestRetainedSessions(t *testing.T) {
	file := filepath.Join(t.TempDir(), "sc.sqlite")
	r, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	st := session.State{OwnUUID: session.NewUUID(), PeerUUID: session.NewUUID(), Version: "1.0.0", NextOwn: -12, LastPeer: 40, PeerSeen: true}
	lost := time.Now().Truncate(time.Millisecond)
	bs := r.RetainedSessions("bssci")
	if err := bs.PutSession("02-00-00-00-00-00-00-B1", st, lost); err != nil {
		t.Fatal(err)
	}
	st.NextOwn = -13 // a second loss replaces the row
	if err := bs.PutSession("02-00-00-00-00-00-00-B1", st, lost); err != nil {
		t.Fatal(err)
	}
	if err := r.RetainedSessions("scaci").PutSession("02-00-00-00-00-00-00-C1", st, lost); err != nil {
		t.Fatal(err)
	}
	r.Close()

	r, err = Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	list, err := r.RetainedSessions("bssci").List()
	if err != nil || len(list) != 1 {
		t.Fatalf("list %v %v", list, err)
	}
	got := list[0]
	if got.Peer != "02-00-00-00-00-00-00-B1" || !bytes.Equal(got.State.OwnUUID, st.OwnUUID) || !bytes.Equal(got.State.PeerUUID, st.PeerUUID) ||
		got.State.Version != "1.0.0" || got.State.NextOwn != -13 || got.State.LastPeer != 40 || !got.State.PeerSeen || !got.Lost.Equal(lost) {
		t.Fatalf("read back %+v", got)
	}
	if err := r.RetainedSessions("bssci").DeleteSession(got.Peer); err != nil {
		t.Fatal(err)
	}
	if list, _ := r.RetainedSessions("bssci").List(); len(list) != 0 {
		t.Fatalf("after delete %v", list)
	}
	if list, _ := r.RetainedSessions("scaci").List(); len(list) != 1 {
		t.Fatalf("scaci %v", list)
	}
}
