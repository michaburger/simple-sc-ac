-- Flags of an uplink from SCACI ulData. NULL for uplinks stored before they were kept.
ALTER TABLE uplink ADD COLUMN dl_open INTEGER;
ALTER TABLE uplink ADD COLUMN response_exp INTEGER;
ALTER TABLE uplink ADD COLUMN dl_ack INTEGER;
-- duplicate is optional in ulData, NULL when the Service Center did not send it.
ALTER TABLE uplink ADD COLUMN duplicate INTEGER;
-- Why an uplink was not decoded: "empty payload", or "detach" for the detach message.
ALTER TABLE uplink ADD COLUMN note TEXT NOT NULL DEFAULT '';

-- The session of an end-point. attach_cnt: attach counter of the last over-the-air attach
-- or detach the Service Center reported, NULL unknown. session_ns: start of the current
-- session (attach, or a packet counter that went down), downlinks sent before it are not
-- acknowledged by later uplinks. detach_packet_cnt: packet counter of the last detach,
-- -1 none.
ALTER TABLE ep_state ADD COLUMN attach_cnt INTEGER;
ALTER TABLE ep_state ADD COLUMN session_ns INTEGER NOT NULL DEFAULT 0;
ALTER TABLE ep_state ADD COLUMN detach_packet_cnt INTEGER NOT NULL DEFAULT -1;

-- Acknowledgement of a sent class A downlink: states acknowledged and unacknowledged.
-- ack_by: dlAck (flag of the next uplink) or dlRxAck. ack_packet_cnt: packet counter of
-- the acknowledging uplink.
ALTER TABLE downlink ADD COLUMN ack_ns INTEGER NOT NULL DEFAULT 0;
ALTER TABLE downlink ADD COLUMN ack_packet_cnt INTEGER NOT NULL DEFAULT -1;
ALTER TABLE downlink ADD COLUMN ack_by TEXT NOT NULL DEFAULT '';
-- A warning given when the downlink was taken, e.g. class A delivery for a class c end-point.
ALTER TABLE downlink ADD COLUMN warning TEXT NOT NULL DEFAULT '';
