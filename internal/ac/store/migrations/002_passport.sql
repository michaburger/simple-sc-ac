-- End-Point Passport: what signatures are verified against, and the anti-rollback state.

-- A manufacturer verification key (ES256 public key) or a trust anchor certificate for
-- the certificate chain in x5c. Stored as PEM.
CREATE TABLE manufacturer_key (
    name       TEXT PRIMARY KEY,
    kind       TEXT NOT NULL CHECK (kind IN ('key', 'anchor')),
    pem        TEXT NOT NULL,
    created_ns INTEGER NOT NULL DEFAULT 0
);

-- iat of the passport record last accepted for an end-point. A record with an older iat
-- is refused. Kept when the end-point is removed, so that an old record cannot bring it
-- back with old keys.
CREATE TABLE passport_iat (
    ep_eui TEXT PRIMARY KEY,
    iat_ns INTEGER NOT NULL
);
