-- Keep approval separate from occupancy when an organizer shortens a booking.
ALTER TABLE dates ADD COLUMN approved_from INTEGER;
ALTER TABLE dates ADD COLUMN approved_until INTEGER;
UPDATE dates SET approved_from=starts_at-60*room_setup, approved_until=ends_at+60*room_teardown WHERE room_uid IS NOT NULL;
