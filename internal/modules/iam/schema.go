package iam

// The life cycles of the specification are enforced here a second time, by the
// database itself, so that a mistake in the program cannot leave a server
// without an Owner, revive an ended session or use a code twice.
var steps = []string{`
CREATE TABLE iam_identity (
  id TEXT PRIMARY KEY,
  login TEXT NOT NULL UNIQUE CHECK (login = lower(login) AND length(login) BETWEEN 1 AND 64),
  name TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 60),
  state TEXT NOT NULL CHECK (state IN ('invited','active','suspended','removed')),
  account TEXT NOT NULL DEFAULT '',
  full_control TEXT NOT NULL DEFAULT '[]',   -- reasons, a JSON list
  handle BLOB NOT NULL UNIQUE CHECK (length(handle) = 32),
  created_at TEXT NOT NULL
) STRICT;
CREATE UNIQUE INDEX iam_identity_account ON iam_identity(account) WHERE account <> '' AND state <> 'removed';
CREATE TRIGGER iam_identity_life BEFORE UPDATE OF state ON iam_identity
WHEN OLD.state <> NEW.state AND (OLD.state || '>' || NEW.state) NOT IN
  ('invited>active','invited>removed','active>suspended','suspended>active','suspended>removed')
BEGIN SELECT RAISE(ABORT, 'this change of a person is not allowed'); END;

CREATE TABLE iam_grant (
  person TEXT NOT NULL REFERENCES iam_identity(id), role TEXT NOT NULL
    CHECK (role IN ('Owner','Administrator','Developer','Operator','Viewer','Guest')),
  given_at TEXT NOT NULL, given_by TEXT NOT NULL,
  PRIMARY KEY (person, role)
) STRICT;

-- There is always at least one active Owner, once there was one.
CREATE VIEW iam_owner AS SELECT i.id FROM iam_identity i JOIN iam_grant g ON g.person = i.id WHERE g.role = 'Owner' AND i.state = 'active';
CREATE TRIGGER iam_last_owner_state BEFORE UPDATE OF state ON iam_identity
WHEN OLD.state = 'active' AND NEW.state <> 'active' AND OLD.id IN (SELECT id FROM iam_owner)
  AND NOT EXISTS (SELECT 1 FROM iam_owner WHERE id <> OLD.id)
BEGIN SELECT RAISE(ABORT, 'the last Owner stays'); END;
CREATE TRIGGER iam_no_delete BEFORE DELETE ON iam_identity
BEGIN SELECT RAISE(ABORT, 'identities are kept for the audit log'); END;
CREATE TRIGGER iam_last_owner_grant BEFORE DELETE ON iam_grant
WHEN OLD.role = 'Owner' AND OLD.person IN (SELECT id FROM iam_owner)
  AND NOT EXISTS (SELECT 1 FROM iam_owner WHERE id <> OLD.person)
BEGIN SELECT RAISE(ABORT, 'the last Owner stays'); END;
CREATE TRIGGER iam_grant_fixed BEFORE UPDATE ON iam_grant
BEGIN SELECT RAISE(ABORT, 'a grant is given or taken, never changed'); END;

CREATE TABLE iam_passkey (
  id TEXT PRIMARY KEY, person TEXT NOT NULL REFERENCES iam_identity(id),
  name TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 40),
  credential_id BLOB NOT NULL UNIQUE,
  host TEXT NOT NULL,                        -- relying party
  credential TEXT NOT NULL,                  -- public part, JSON
  sign_count INTEGER NOT NULL,
  blocked INTEGER NOT NULL DEFAULT 0 CHECK (blocked IN (0,1)),
  created_at TEXT NOT NULL, used_at TEXT NOT NULL DEFAULT ''
) STRICT;
CREATE INDEX iam_passkey_person ON iam_passkey(person);
CREATE TRIGGER iam_passkey_blocked BEFORE UPDATE OF blocked ON iam_passkey WHEN OLD.blocked = 1 AND NEW.blocked = 0
BEGIN SELECT RAISE(ABORT, 'a blocked passkey stays blocked'); END;

CREATE TABLE iam_password (
  person TEXT PRIMARY KEY REFERENCES iam_identity(id), hash TEXT NOT NULL, changed_at TEXT NOT NULL
) STRICT;

CREATE TABLE iam_totp (
  id TEXT PRIMARY KEY, person TEXT NOT NULL REFERENCES iam_identity(id),
  name TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 40),
  secret BLOB NOT NULL,                      -- sealed with the master key
  active INTEGER NOT NULL DEFAULT 0 CHECK (active IN (0,1)),
  created_at TEXT NOT NULL, used_at TEXT NOT NULL DEFAULT ''
) STRICT;
CREATE INDEX iam_totp_person ON iam_totp(person);
CREATE TRIGGER iam_totp_limit BEFORE INSERT ON iam_totp WHEN (SELECT count(*) FROM iam_totp WHERE person = NEW.person) >= 5
BEGIN SELECT RAISE(ABORT, 'at most five apps for each person'); END;
-- The key makes the second use of a code impossible, also at the same moment.
CREATE TABLE iam_totp_used (
  factor TEXT NOT NULL REFERENCES iam_totp(id) ON DELETE CASCADE, step INTEGER NOT NULL, nr INTEGER NOT NULL,
  PRIMARY KEY (factor, step)
) STRICT;

CREATE TABLE iam_recovery_set (
  person TEXT PRIMARY KEY REFERENCES iam_identity(id), id TEXT NOT NULL UNIQUE, salt BLOB NOT NULL,
  saved INTEGER NOT NULL DEFAULT 0 CHECK (saved IN (0,1)), created_at TEXT NOT NULL
) STRICT;
CREATE TABLE iam_recovery (
  set_id TEXT NOT NULL REFERENCES iam_recovery_set(id) ON DELETE CASCADE, hash BLOB NOT NULL, used_at TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (set_id, hash)
) STRICT;
CREATE TRIGGER iam_recovery_once BEFORE UPDATE ON iam_recovery WHEN OLD.used_at <> ''
BEGIN SELECT RAISE(ABORT, 'a recovery code works once'); END;

CREATE TABLE iam_session (
  id TEXT PRIMARY KEY,
  token BLOB UNIQUE,                         -- SHA-256 of the reference in the browser
  person TEXT NOT NULL REFERENCES iam_identity(id),
  state TEXT NOT NULL CHECK (state IN ('active','locked','ended')),
  method TEXT NOT NULL, device TEXT NOT NULL, ip TEXT NOT NULL, mode TEXT NOT NULL CHECK (mode IN ('tunnel','public')),
  stay INTEGER NOT NULL CHECK (stay IN (0,1)),
  must TEXT NOT NULL DEFAULT '',             -- 'password': nothing else until it is changed
  created_at TEXT NOT NULL, seen_at TEXT NOT NULL,
  confirmed_at TEXT NOT NULL DEFAULT '', confirmed_until TEXT NOT NULL DEFAULT '',
  confirmed_for TEXT NOT NULL DEFAULT '', confirmed_by TEXT NOT NULL DEFAULT '', confirmed_once INTEGER NOT NULL DEFAULT 0,
  confirmed_ip TEXT NOT NULL DEFAULT '',
  failed INTEGER NOT NULL DEFAULT 0,         -- wrong identity checks in a row
  ended_at TEXT NOT NULL DEFAULT '', reason TEXT NOT NULL DEFAULT '', ended_by TEXT NOT NULL DEFAULT '',
  CHECK ((state = 'ended') = (token IS NULL)),
  CHECK (state = 'active' OR confirmed_until = '')
) STRICT;
CREATE INDEX iam_session_person ON iam_session(person, state);
CREATE TRIGGER iam_session_start BEFORE INSERT ON iam_session
WHEN NEW.state <> 'active' OR coalesce((SELECT state FROM iam_identity WHERE id = NEW.person), '') <> 'active'
BEGIN SELECT RAISE(ABORT, 'only an active person gets a session'); END;
CREATE TRIGGER iam_session_life BEFORE UPDATE OF state ON iam_session
WHEN OLD.state <> NEW.state AND (OLD.state || '>' || NEW.state) NOT IN ('active>locked','active>ended','locked>ended')
BEGIN SELECT RAISE(ABORT, 'this change of a session is not allowed'); END;
CREATE TRIGGER iam_session_fixed BEFORE UPDATE OF token, person, created_at ON iam_session
WHEN OLD.person <> NEW.person OR OLD.created_at <> NEW.created_at OR (NEW.token IS NOT NULL AND OLD.token IS NOT NEW.token)
BEGIN SELECT RAISE(ABORT, 'a session never changes its person or reference'); END;
-- Whoever is no longer active has no session, whatever changed the state.
CREATE TRIGGER iam_identity_ends_sessions AFTER UPDATE OF state ON iam_identity WHEN NEW.state <> 'active'
BEGIN UPDATE iam_session SET state = 'ended', token = NULL, confirmed_until = '', ended_at = strftime('%Y-%m-%dT%H:%M:%fZ','now'), reason = 'person'
  WHERE person = NEW.id AND state <> 'ended'; END;

CREATE TABLE iam_device (
  token BLOB PRIMARY KEY, id TEXT NOT NULL UNIQUE, person TEXT NOT NULL REFERENCES iam_identity(id),
  name TEXT NOT NULL, used_at TEXT NOT NULL
) STRICT;
CREATE INDEX iam_device_person ON iam_device(person, used_at);

CREATE TABLE iam_block (
  network TEXT PRIMARY KEY, at TEXT NOT NULL, until TEXT NOT NULL, accounts INTEGER NOT NULL, failures INTEGER NOT NULL
) STRICT;
`, `
-- Grants with a scope, a period, a giver and a reason (PRM). They replace the
-- plain roles of the first step. An ended grant is kept for the history.
CREATE TABLE iam_right (
  id TEXT PRIMARY KEY, person TEXT NOT NULL REFERENCES iam_identity(id),
  role TEXT NOT NULL DEFAULT '' CHECK (role IN ('','Owner','Administrator','Developer','Operator','Viewer','Guest')),
  permission TEXT NOT NULL DEFAULT '',
  scope TEXT NOT NULL CHECK (scope IN ('everything','project','environment','folder','container','database','service')),
  target TEXT NOT NULL DEFAULT '', env TEXT NOT NULL DEFAULT '', label TEXT NOT NULL DEFAULT '',
  except_for TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(except_for)),
  since TEXT NOT NULL, until TEXT NOT NULL DEFAULT '', remind TEXT NOT NULL DEFAULT 'offer' CHECK (remind IN ('remind','offer')),
  reminded TEXT NOT NULL DEFAULT '',
  session TEXT NOT NULL DEFAULT '',          -- raised rights count in one browser only
  given_by TEXT NOT NULL DEFAULT '', giver TEXT NOT NULL, reason TEXT NOT NULL DEFAULT '',
  ended_at TEXT NOT NULL DEFAULT '', ended_by TEXT NOT NULL DEFAULT '', ended_why TEXT NOT NULL DEFAULT '',
  CHECK ((role = '') <> (permission = '')),
  CHECK ((scope = 'everything') = (target = '')),
  CHECK (role NOT IN ('Owner','Administrator') OR (scope = 'everything' AND except_for = '[]')),
  CHECK (role <> 'Owner' OR (until = '' AND session = '')),
  CHECK (role <> 'Guest' OR until <> ''),
  CHECK (session = '' OR until <> ''),
  CHECK (until = '' OR until GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9]Z')
) STRICT;
CREATE INDEX iam_right_person ON iam_right(person, ended_at);
CREATE UNIQUE INDEX iam_right_owner ON iam_right(person) WHERE role = 'Owner' AND ended_at = '';
CREATE UNIQUE INDEX iam_right_raised ON iam_right(session) WHERE session <> '' AND ended_at = '';
INSERT INTO iam_right (id, person, role, scope, since, until, giver)
  SELECT lower(hex(randomblob(12))), person, role, 'everything', given_at,
    CASE role WHEN 'Guest' THEN strftime('%Y-%m-%dT%H:%M:%fZ','now','+7 days') ELSE '' END, given_by FROM iam_grant;

DROP TRIGGER iam_last_owner_state;
DROP TRIGGER iam_last_owner_grant;
DROP TRIGGER iam_grant_fixed;
DROP VIEW iam_owner;
DROP TABLE iam_grant;

CREATE VIEW iam_owner AS SELECT i.id FROM iam_identity i JOIN iam_right g ON g.person = i.id WHERE g.role = 'Owner' AND g.ended_at = '' AND i.state = 'active';
CREATE TRIGGER iam_last_owner_state BEFORE UPDATE OF state ON iam_identity
WHEN OLD.state = 'active' AND NEW.state <> 'active' AND OLD.id IN (SELECT id FROM iam_owner)
  AND NOT EXISTS (SELECT 1 FROM iam_owner WHERE id <> OLD.id)
BEGIN SELECT RAISE(ABORT, 'the last Owner stays'); END;
CREATE TRIGGER iam_right_last_owner BEFORE UPDATE OF ended_at ON iam_right
WHEN OLD.role = 'Owner' AND OLD.ended_at = '' AND NEW.ended_at <> '' AND OLD.person IN (SELECT id FROM iam_owner)
  AND NOT EXISTS (SELECT 1 FROM iam_owner WHERE id <> OLD.person)
BEGIN SELECT RAISE(ABORT, 'the last Owner stays'); END;
CREATE TRIGGER iam_right_no_delete BEFORE DELETE ON iam_right
BEGIN SELECT RAISE(ABORT, 'grants are kept for the history'); END;
-- What was given is never rewritten. Only its end, its scope and the reminder
-- can change, and only while it counts.
CREATE TRIGGER iam_right_fixed BEFORE UPDATE ON iam_right
WHEN OLD.ended_at <> '' OR NEW.id <> OLD.id OR NEW.person <> OLD.person OR NEW.role <> OLD.role OR NEW.permission <> OLD.permission
  OR NEW.session <> OLD.session OR NEW.since <> OLD.since OR NEW.given_by <> OLD.given_by OR NEW.giver <> OLD.giver
BEGIN SELECT RAISE(ABORT, 'a grant is given or ended, never rewritten'); END;
CREATE TRIGGER iam_right_start BEFORE INSERT ON iam_right
WHEN coalesce((SELECT state FROM iam_identity WHERE id = NEW.person), '') = 'removed'
BEGIN SELECT RAISE(ABORT, 'a removed person gets no rights'); END;
-- Raised rights end with their session.
CREATE TRIGGER iam_session_ends_raise AFTER UPDATE OF state ON iam_session WHEN NEW.state <> 'active'
BEGIN UPDATE iam_right SET ended_at = strftime('%Y-%m-%dT%H:%M:%fZ','now'), ended_why = 'removed' WHERE session = NEW.id AND ended_at = ''; END;
`, `
-- A Guest sees one project, never the whole server with its projects.
CREATE TRIGGER iam_right_guest BEFORE INSERT ON iam_right
WHEN NEW.role = 'Guest' AND NEW.scope = 'everything' AND NEW.except_for = '[]'
BEGIN SELECT RAISE(ABORT, 'a Guest sees one project'); END;
CREATE TRIGGER iam_right_guest_scope BEFORE UPDATE OF scope, except_for ON iam_right
WHEN NEW.role = 'Guest' AND NEW.scope = 'everything' AND NEW.except_for = '[]'
BEGIN SELECT RAISE(ABORT, 'a Guest sees one project'); END;
`}
