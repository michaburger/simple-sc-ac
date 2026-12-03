-- Blueprints by typeEui, the blueprint of each end-point, and the decoded uplinks.

CREATE TABLE blueprint (
    type_eui   TEXT PRIMARY KEY,
    json       TEXT NOT NULL,
    source     TEXT NOT NULL DEFAULT 'manual',
    created_ns INTEGER NOT NULL DEFAULT 0
);

-- typeEui of the blueprint the uplinks of the end-point are decoded with, empty: none.
ALTER TABLE end_point ADD COLUMN blueprint TEXT NOT NULL DEFAULT '';

-- The decoded values as JSON, or the reason why decoding failed. Both empty: not decoded.
ALTER TABLE uplink ADD COLUMN decoded TEXT NOT NULL DEFAULT '';
ALTER TABLE uplink ADD COLUMN decode_error TEXT NOT NULL DEFAULT '';
