-- The undelivered uplinks, the buffer for the Application Centers, are read often while
-- the delivery catches up.
CREATE INDEX uplink_undelivered ON uplink (id) WHERE delivered = 0;
