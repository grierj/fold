-- 6-digit one-time sign-in codes alongside emailed sign-in links (R111).
-- Valid for 15 minutes, tied to the same single-use link row, and cleared
-- after 5 wrong tries so each code allows at most 5 guesses even across restarts.
ALTER TABLE links ADD COLUMN code_hash BLOB;
ALTER TABLE links ADD COLUMN code_expires_at INTEGER;
ALTER TABLE links ADD COLUMN code_tries INTEGER NOT NULL DEFAULT 0;
