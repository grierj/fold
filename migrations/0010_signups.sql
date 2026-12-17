ALTER TABLE dates ADD COLUMN signup_title TEXT NOT NULL DEFAULT ''; -- text
ALTER TABLE dates ADD COLUMN signup_note TEXT NOT NULL DEFAULT ''; -- text

CREATE TABLE signup_slots (
    id INTEGER PRIMARY KEY,
    uid TEXT NOT NULL UNIQUE,
    date_id INTEGER NOT NULL REFERENCES dates(id),
    title TEXT NOT NULL, -- text
    note TEXT NOT NULL DEFAULT '', -- text
    needed INTEGER CHECK (needed IS NULL OR needed > 0),
    position INTEGER NOT NULL,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
) STRICT;
CREATE INDEX signup_slots_date ON signup_slots(date_id, position, id);

CREATE TABLE signup_claims (
    id INTEGER PRIMARY KEY,
    uid TEXT NOT NULL UNIQUE,
    slot_id INTEGER NOT NULL REFERENCES signup_slots(id),
    date_id INTEGER NOT NULL REFERENCES dates(id),
    person_id INTEGER REFERENCES people(id),
    guest_name TEXT NOT NULL DEFAULT '', -- personal
    quantity INTEGER NOT NULL DEFAULT 1 CHECK (quantity BETWEEN 1 AND 100),
    note TEXT NOT NULL DEFAULT '', -- text
    added_by INTEGER REFERENCES people(id),
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    CHECK ((person_id IS NULL) = (guest_name <> ''))
) STRICT;
CREATE INDEX signup_claims_slot ON signup_claims(slot_id, created_at, id);
CREATE INDEX signup_claims_date ON signup_claims(date_id, person_id);
CREATE INDEX signup_claims_person ON signup_claims(person_id) WHERE person_id IS NOT NULL;

CREATE VIEW counted_signup_claims AS
    SELECT c.id, c.uid, c.slot_id, c.date_id, c.person_id, c.guest_name, c.quantity,
           c.note, c.added_by, c.created_at, c.updated_at
    FROM signup_claims c LEFT JOIN people p ON p.id = c.person_id
    WHERE c.person_id IS NULL OR p.status IN ('active', 'guest');
