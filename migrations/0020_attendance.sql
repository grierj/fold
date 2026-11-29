-- Slice 4, milestone 4: attendance (R75).

-- One row per person marked present on a date. Who marked them is in the
-- audit log, not here. Erasure clears a person's rows by person_id.
CREATE TABLE attendance (
  date_id   INTEGER NOT NULL REFERENCES dates(id),
  person_id INTEGER NOT NULL REFERENCES people(id),
  PRIMARY KEY (date_id, person_id)
) STRICT, WITHOUT ROWID;

-- Visitors without an account are a count on their date, and nothing else
-- about them is kept (R75).
ALTER TABLE dates ADD COLUMN visitors INTEGER NOT NULL DEFAULT 0 CHECK (visitors BETWEEN 0 AND 500);
