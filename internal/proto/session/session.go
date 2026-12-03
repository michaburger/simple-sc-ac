// Package session keeps what is needed to resume a BSSCI or SCACI session after a
// connection loss: the session UUIDs of both sides and the operation IDs.
//
// A session is resumed when the opener names the session UUID of the previous
// connection, the acceptor still has that session, and the operation IDs agree: the
// acceptor knows the opener's operations up to the ID the opener requires, and the
// opener knows no acceptor operation that the acceptor never started. Operation IDs then
// continue from the previous session. Operations that were not complete at the loss are
// not repeated by this package.
package session

import (
	"bytes"
	"crypto/rand"
	"sync"
	"time"
)

// NewUUID returns a random version 4 UUID.
func NewUUID() []byte {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return b
}

// State is one side's view of a session.
type State struct {
	OwnUUID  []byte
	PeerUUID []byte
	Version  string
	NextOwn  int64 // next own operation ID
	LastPeer int64 // last operation ID of the peer
	PeerSeen bool
}

// Retained keeps ended sessions on the acceptor side, by peer EUI.
type Retained struct {
	Retention time.Duration
	mu        sync.Mutex
	m         map[string]retained
}

type retained struct {
	State
	until time.Time
}

// Keep remembers the state of a session that ended.
func (r *Retained) Keep(peer string, st State) {
	if r.Retention <= 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.m == nil {
		r.m = map[string]retained{}
	}
	r.m[peer] = retained{State: st, until: time.Now().Add(r.Retention)}
}

// Request is what the opener sent in its connect for a resume.
type Request struct {
	PeerUUID     []byte
	Version      string
	PeerOpID     *int64 // minimum opener operation ID the acceptor has to know
	KnownOwnOpID *int64 // maximum acceptor operation ID the opener knows
}

// Take returns the session to resume and forgets it, or false for a new session.
func (r *Retained) Take(peer string, q Request) (State, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	old, ok := r.m[peer]
	delete(r.m, peer)
	if !ok || time.Now().After(old.until) || len(q.PeerUUID) == 0 || !bytes.Equal(q.PeerUUID, old.PeerUUID) || q.Version != old.Version {
		return State{}, false
	}
	if q.PeerOpID != nil && (!old.PeerSeen || old.LastPeer < *q.PeerOpID) {
		return State{}, false
	}
	if q.KnownOwnOpID != nil && *q.KnownOwnOpID < old.NextOwn+1 {
		return State{}, false // the opener knows an acceptor ID that was never used
	}
	return old.State, true
}

// Forget drops a retained session, e.g. after the peer was removed.
func (r *Retained) Forget(peer string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.m, peer)
}

// ConnectFields returns the resume fields of the opener's connect for a previous
// session, under the names of the interface: e.g. snBsUuid, snBsOpId and snScOpId. With
// no previous session it returns a new UUID only.
func ConnectFields(prev *State, uuidField, ownOpField, peerOpField string) (map[string]any, []byte) {
	if prev == nil || len(prev.OwnUUID) == 0 {
		u := NewUUID()
		return map[string]any{uuidField: u}, u
	}
	f := map[string]any{uuidField: prev.OwnUUID, ownOpField: prev.NextOwn - 1}
	if prev.PeerSeen {
		f[peerOpField] = prev.LastPeer
	}
	return f, prev.OwnUUID
}
