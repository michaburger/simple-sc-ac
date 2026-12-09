package registry

import (
	"log/slog"
	"time"

	"github.com/michaburger/simple-sc-ac/internal/proto/session"
)

// Sessions is the table of retained sessions of one interface (bssci or scaci). It
// implements session.Store.
type Sessions struct {
	r     *Registry
	iface string
}

// RetainedSessions returns the retained sessions of an interface.
func (r *Registry) RetainedSessions(iface string) *Sessions { return &Sessions{r: r, iface: iface} }

// PutSession writes or replaces the retained session of a peer.
func (s *Sessions) PutSession(peer string, st session.State, lost time.Time) error {
	_, err := s.r.db.Exec(`INSERT INTO retained_session (iface, peer_eui, own_uuid, peer_uuid, version, next_own, last_peer, peer_seen, lost_ns)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (iface, peer_eui) DO UPDATE SET own_uuid = excluded.own_uuid, peer_uuid = excluded.peer_uuid,
		version = excluded.version, next_own = excluded.next_own, last_peer = excluded.last_peer,
		peer_seen = excluded.peer_seen, lost_ns = excluded.lost_ns`,
		s.iface, peer, st.OwnUUID, st.PeerUUID, st.Version, st.NextOwn, st.LastPeer, b2i(st.PeerSeen), lost.UnixNano())
	return err
}

// DeleteSession deletes the retained session of a peer.
func (s *Sessions) DeleteSession(peer string) error {
	_, err := s.r.db.Exec(`DELETE FROM retained_session WHERE iface = ? AND peer_eui = ?`, s.iface, peer)
	return err
}

// List reads all retained sessions of the interface. A row that cannot be read is
// returned with an empty state, so that the caller drops it.
func (s *Sessions) List() ([]session.Stored, error) {
	rows, err := s.r.db.Query(`SELECT peer_eui, own_uuid, peer_uuid, version, next_own, last_peer, peer_seen, lost_ns FROM retained_session WHERE iface = ? ORDER BY peer_eui`, s.iface)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []session.Stored
	for rows.Next() {
		var x session.Stored
		var seen int
		var lost int64
		if err := rows.Scan(&x.Peer, &x.State.OwnUUID, &x.State.PeerUUID, &x.State.Version, &x.State.NextOwn, &x.State.LastPeer, &seen, &lost); err != nil {
			x.State = session.State{}
		}
		x.State.PeerSeen, x.Lost = seen == 1, time.Unix(0, lost)
		out = append(out, x)
	}
	return out, rows.Err()
}

// Attach makes rt write its sessions to this table and loads the stored ones into it, at
// the start of a server. Expired and unusable rows are deleted and logged.
func (s *Sessions) Attach(rt *session.Retained, log *slog.Logger) {
	rt.Store = s
	rt.OnError = func(op string, err error) { log.Warn("retained session store", "op", op, "err", err) }
	list, err := s.List()
	if err != nil {
		log.Warn("retained sessions not loaded", "err", err)
		return
	}
	n, dropped := rt.Load(list)
	for peer, why := range dropped {
		log.Info("retained session dropped", "peer", peer, "reason", why.Error())
	}
	if n > 0 {
		log.Info("retained sessions loaded for resume", "count", n)
	}
}
