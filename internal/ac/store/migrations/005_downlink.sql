-- Downlinks of the AC. id is the queue ID towards the Service Center. state: held (in the
-- AC queue until the next uplink that opens a window), queued (at the Service Center),
-- sent, expired, invalid, revoked, failed. request and result are JSON.
CREATE TABLE downlink (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    ep_eui     TEXT NOT NULL,
    sc_name    TEXT NOT NULL DEFAULT '',
    state      TEXT NOT NULL,
    request    TEXT NOT NULL,
    result     TEXT NOT NULL DEFAULT '{}',
    error      TEXT NOT NULL DEFAULT '',
    created_ns INTEGER NOT NULL,
    updated_ns INTEGER NOT NULL
);
CREATE INDEX downlink_ep ON downlink (ep_eui, state);

-- DL RX acknowledge, status and statistics reports of end-points.
CREATE TABLE dl_report (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    ep_eui      TEXT NOT NULL,
    sc_name     TEXT NOT NULL,
    command     TEXT NOT NULL,
    report      TEXT NOT NULL,
    received_ns INTEGER NOT NULL
);
CREATE INDEX dl_report_ep ON dl_report (ep_eui);
