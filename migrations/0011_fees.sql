ALTER TABLE events ADD COLUMN fee_cents INTEGER CHECK (fee_cents IS NULL OR fee_cents > 0);
ALTER TABLE events ADD COLUMN fee_note TEXT NOT NULL DEFAULT ''; -- text

CREATE TABLE event_fees (
    event_id INTEGER NOT NULL REFERENCES events(id),
    person_id INTEGER NOT NULL REFERENCES people(id),
    status TEXT NOT NULL CHECK (status IN ('unpaid', 'paid', 'waived')),
    note TEXT NOT NULL DEFAULT '', -- personal
    marked_by INTEGER REFERENCES people(id),
    marked_at INTEGER NOT NULL,
    PRIMARY KEY (event_id, person_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX event_fees_person ON event_fees(person_id);
