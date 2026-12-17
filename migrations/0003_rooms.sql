-- The original room rows remain after retirement. Import is available only
-- until the first successful insert, including after retiring the last room.
CREATE TABLE rooms (
  id INTEGER PRIMARY KEY,
  uid TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL, -- text
  capacity INTEGER NOT NULL CHECK (capacity > 0),
  features TEXT NOT NULL DEFAULT '', -- text
  hidden INTEGER NOT NULL CHECK (hidden IN (0, 1)),
  approval INTEGER NOT NULL CHECK (approval IN (0, 1)),
  setup_minutes INTEGER NOT NULL DEFAULT 0 CHECK (setup_minutes >= 0),
  teardown_minutes INTEGER NOT NULL DEFAULT 0 CHECK (teardown_minutes >= 0),
  version INTEGER NOT NULL DEFAULT 1,
  retired INTEGER NOT NULL DEFAULT 0 CHECK (retired IN (0, 1))
) STRICT;
CREATE UNIQUE INDEX rooms_active_name ON rooms(name COLLATE NOCASE) WHERE retired = 0;
