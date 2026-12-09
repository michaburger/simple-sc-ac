// Package session keeps what is needed to resume a BSSCI or SCACI session after a
// connection loss: the session UUIDs of both sides and the operation IDs.
//
// A session is resumed when the opener names the session UUID of the previous
// connection, the acceptor still has that session, and the operation IDs agree: the
// acceptor knows the opener's operations up to the ID the opener requires, and the
// opener knows no acceptor operation that the acceptor never started. Operation IDs then
// continue from the previous session. Operations that were not complete at the loss are
// not repeated by this package.
//
// Retained sessions can be written to a Store, so that a resume also works after the
// acceptor restarted.
package session

import (
	"bytes"
	"crypto/rand"
	"errors"
	"math"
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

// Check tells whether a retained acceptor state can be used: both UUIDs with 16 bytes, a
// version, a next own (acceptor, negative) operation ID that is not the last possible
// one, and a peer operation ID that is not negative and not the last possible one.
func (st State) Check() error {
	switch {
	case len(st.OwnUUID) != 16 || len(st.PeerUUID) != 16:
		return errors.New("session UUID is not 16 bytes")
	case st.Version == "":
		return errors.New("no version")
	case st.NextOwn >= 0 || st.NextOwn == math.MinInt64:
		return errors.New("next own operation ID out of range")
	case st.LastPeer < 0 || st.LastPeer == math.MaxInt64:
		return errors.New("last peer operation ID out of range")
	}
	return nil
}

// Store keeps retained sessions across a restart, e.g. a table in the registry. Keep
// writes, Take and Forget delete. The map in memory decides, the store is its copy.
type Store interface {
	PutSession(peer string, st State, lost time.Time) error
	DeleteSession(peer string) error
}

// Stored is one retained session read back from a Store.
type Stored struct {
	Peer  string
	State State
	Lost  time.Time
}

// Retained keeps ended sessions on the acceptor side, by peer EUI.
type Retained struct {
	Retention time.Duration
	Store     Store                      // optional
	OnError   func(op string, err error) // optional, store errors
	mu        sync.Mutex
	m         map[string]retained
}

type retained struct {
	State
	lost time.Time
}

func (r *Retained) storeErr(op string, err error) {
	if err != nil && r.OnError != nil {
		r.OnError(op, err)
	}
}

// Keep remembers the state of a session that ended.
func (r *Retained) Keep(peer string, st State) {
	if r.Retention <= 0 {
		return
	}
	lost := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.m == nil {
		r.m = map[string]retained{}
	}
	r.m[peer] = retained{State: st, lost: lost}
	if r.Store != nil {
		r.storeErr("keep", r.Store.PutSession(peer, st, lost))
	}
}

// Load puts sessions read from the Store back, e.g. at start. Sessions that are expired
// or fail Check are deleted from the Store and returned as dropped, with the reason. With
// resume off every stored session is deleted.
func (r *Retained) Load(list []Stored) (loaded int, dropped map[string]error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.m == nil {
		r.m = map[string]retained{}
	}
	now := time.Now()
	for _, x := range list {
		err := x.State.Check()
		switch {
		case err != nil:
		case r.Retention <= 0:
			err = errors.New("resume is off")
		case now.After(x.Lost.Add(r.Retention)):
			err = errors.New("expired")
		}
		if err != nil {
			if dropped == nil {
				dropped = map[string]error{}
			}
			dropped[x.Peer] = err
			if r.Store != nil {
				r.storeErr("load", r.Store.DeleteSession(x.Peer))
			}
			continue
		}
		r.m[x.Peer] = retained{State: x.State, lost: x.Lost}
		loaded++
	}
	return loaded, dropped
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
	if ok && r.Store != nil {
		r.storeErr("take", r.Store.DeleteSession(peer))
	}
	if !ok || time.Now().After(old.lost.Add(r.Retention)) || len(q.PeerUUID) == 0 || !bytes.Equal(q.PeerUUID, old.PeerUUID) || q.Version != old.Version {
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
	if r.Store != nil {
		r.storeErr("forget", r.Store.DeleteSession(peer))
	}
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
