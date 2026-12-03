-- End-Point Passport import: what an end-point brings from its passport, the AC's
-- key-encryption keys, and the history of imports.

ALTER TABLE end_point ADD COLUMN profile TEXT NOT NULL DEFAULT '';
-- Further fields for SCACI reg as a JSON object, e.g. syncUphold or ulUlp.
ALTER TABLE end_point ADD COLUMN reg_extra TEXT NOT NULL DEFAULT '{}';
ALTER TABLE end_point ADD COLUMN app_key TEXT NOT NULL DEFAULT '';
ALTER TABLE end_point ADD COLUMN source TEXT NOT NULL DEFAULT 'manual';
ALTER TABLE end_point ADD COLUMN protocol_descriptor TEXT NOT NULL DEFAULT '';
-- The effective passport record without key material, as JSON.
ALTER TABLE end_point ADD COLUMN passport TEXT NOT NULL DEFAULT '';

-- Key-encryption keys for encKeys, selected by kid: an RSA private key (PEM) for
-- RSA-OAEP-256 or a pre-shared AES-256 key (hex) for A256KW.
CREATE TABLE passport_key (
    kid        TEXT PRIMARY KEY,
    alg        TEXT NOT NULL CHECK (alg IN ('RSA-OAEP-256', 'A256KW')),
    material   TEXT NOT NULL,
    created_ns INTEGER NOT NULL DEFAULT 0
);

-- One row per import, the report gives the reason for every rejected end-point.
CREATE TABLE passport_import (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    name       TEXT NOT NULL DEFAULT '',
    created_ns INTEGER NOT NULL,
    accepted   INTEGER NOT NULL,
    rejected   INTEGER NOT NULL,
    report     TEXT NOT NULL
);
