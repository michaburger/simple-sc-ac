-- Diagnostics per end-point: uplinks dropped because the end-point is not attached, or
-- as a replay (packet counter not above the stored one), the time of the last attPrp
-- and of the last stored uplink (SC clock, nanoseconds UTC, 0 = never).
ALTER TABLE end_point ADD COLUMN dropped_detached INTEGER NOT NULL DEFAULT 0;
ALTER TABLE end_point ADD COLUMN dropped_replay INTEGER NOT NULL DEFAULT 0;
ALTER TABLE end_point ADD COLUMN att_prp_ns INTEGER NOT NULL DEFAULT 0;
ALTER TABLE end_point ADD COLUMN last_uplink_ns INTEGER NOT NULL DEFAULT 0;

-- The base stations that hold the attachment of an end-point: the one of the
-- over-the-air attach and those that confirmed an attPrp.
CREATE TABLE ep_attachment (
    ep_eui  TEXT NOT NULL,
    bs_eui  TEXT NOT NULL,
    at_ns   INTEGER NOT NULL,
    PRIMARY KEY (ep_eui, bs_eui)
);

-- Refused downlink requests are kept with state failed and the error.
ALTER TABLE downlink ADD COLUMN error_code INTEGER NOT NULL DEFAULT 0;
ALTER TABLE downlink ADD COLUMN error_message TEXT NOT NULL DEFAULT '';
