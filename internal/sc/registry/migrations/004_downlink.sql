-- Downlinks an Application Center queued. id is the queue ID towards the base station,
-- ac_que_id the one the AC chose. result holds the last result fields as JSON.
CREATE TABLE downlink (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    ac_eui     TEXT NOT NULL,
    ac_que_id  INTEGER NOT NULL,
    ep_eui     TEXT NOT NULL,
    bs_eui     TEXT NOT NULL,
    state      TEXT NOT NULL,
    created_ns INTEGER NOT NULL,
    updated_ns INTEGER NOT NULL,
    result     TEXT NOT NULL DEFAULT '{}'
);
CREATE INDEX downlink_ac ON downlink (ac_eui, ep_eui, ac_que_id);
