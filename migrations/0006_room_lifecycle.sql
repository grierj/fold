ALTER TABLE dates ADD COLUMN needs_room INTEGER NOT NULL DEFAULT 0 CHECK(needs_room IN (0,1));
ALTER TABLE dates ADD COLUMN seat_limit INTEGER CHECK(seat_limit>0);
