-- Payload decoder of an end-point other than a blueprint. decoder: oms (wireless M-Bus /
-- OMS telegrams). oms_key is the AES-128 key of the meter as upper case hex, oms_address
-- the meter address (ID-MAN-VV-TT) for telegrams that carry none. Kept apart from
-- end_point, so that replacing an end-point (passport import, legacy MQTT) keeps it.
CREATE TABLE ep_decoder (
    ep_eui      TEXT PRIMARY KEY,
    decoder     TEXT NOT NULL CHECK (decoder IN ('oms')),
    oms_key     TEXT NOT NULL DEFAULT '',
    oms_address TEXT NOT NULL DEFAULT ''
);
