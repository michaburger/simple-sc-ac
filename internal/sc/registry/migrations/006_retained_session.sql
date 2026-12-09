-- Retained BSSCI and SCACI sessions, for a session resume after an SC restart. One row
-- per interface and peer, written when a session is lost, deleted when the peer connects
-- again. lost_ns plus the session retention is the expiry.
CREATE TABLE retained_session (
    iface     TEXT    NOT NULL,
    peer_eui  TEXT    NOT NULL,
    own_uuid  BLOB    NOT NULL,
    peer_uuid BLOB    NOT NULL,
    version   TEXT    NOT NULL,
    next_own  INTEGER NOT NULL,
    last_peer INTEGER NOT NULL,
    peer_seen INTEGER NOT NULL,
    lost_ns   INTEGER NOT NULL,
    PRIMARY KEY (iface, peer_eui)
);
