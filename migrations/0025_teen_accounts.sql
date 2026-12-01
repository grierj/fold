-- Null for adults, including existing members who already attested they are 18.
ALTER TABLE people ADD COLUMN teen_birth_date TEXT -- personal
  CHECK (teen_birth_date IS NULL OR (length(teen_birth_date) = 10 AND is_admin = 0 AND status IN ('pending','active','disabled')));

-- The signed-in guardian and the administrator each act on the same relationship.
CREATE TABLE teen_guardians (
  teen_id     INTEGER PRIMARY KEY REFERENCES people(id) ON DELETE CASCADE,
  guardian_id INTEGER NOT NULL REFERENCES people(id),
  guardian_at INTEGER,
  admin_id    INTEGER REFERENCES people(id),
  approved_at INTEGER,
  CHECK (teen_id <> guardian_id),
  CHECK ((approved_at IS NULL) = (admin_id IS NULL))
) STRICT;

-- Either the inviting admin agreed, or the teen accepted and an admin still needs to decide.
ALTER TABLE invitations ADD COLUMN teen_agreement TEXT
  CHECK (teen_agreement IS NULL OR (teen_agreement IN ('admin', 'teen') AND person_id IS NOT NULL));

-- The same live invitation is shown in the teen's notice, the roster and the admin's queue.
CREATE VIEW live_group_invitations AS
  SELECT i.*, p.name AS invitee_name, g.name AS group_name
  FROM invitations i JOIN groups g ON g.id = i.group_id JOIN people p ON p.id = i.person_id
  JOIN people inviter ON inviter.id = i.inviter_id
  WHERE i.state = 'open' AND p.status = 'active' AND g.status = 'active' AND inviter.status = 'active'
    AND (inviter.is_admin = 1 OR EXISTS (SELECT 1 FROM active_memberships am
      WHERE am.group_id = i.group_id AND am.person_id = i.inviter_id AND am.role = 'leader'));
