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
`, `
-- Access tokens for programs (IAM-12). Only a slow hash of the secret is here.
CREATE TABLE iam_token (
  id TEXT PRIMARY KEY CHECK (length(id) = 24),
  person TEXT NOT NULL REFERENCES iam_identity(id),
  name TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 60),
  hash TEXT NOT NULL,
  rights TEXT NOT NULL CHECK (json_valid(rights)),
  networks TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(networks)),
  parent TEXT NOT NULL DEFAULT '',           -- the token that made it
  days INTEGER NOT NULL CHECK (days BETWEEN 1 AND 366),
  created_at TEXT NOT NULL, until TEXT NOT NULL CHECK (until GLOB '[0-9][0-9][0-9][0-9]-*Z'),
  state TEXT NOT NULL DEFAULT 'active' CHECK (state IN ('active','paused','ended')),
  paused_at TEXT NOT NULL DEFAULT '', paused_why TEXT NOT NULL DEFAULT '' CHECK (paused_why IN ('','emergency','limits')),
  used_at TEXT NOT NULL DEFAULT '', used_ip TEXT NOT NULL DEFAULT '', used_by TEXT NOT NULL DEFAULT '',
  ended_at TEXT NOT NULL DEFAULT '', ended_by TEXT NOT NULL DEFAULT '', ended_why TEXT NOT NULL DEFAULT '',
  CHECK ((state = 'ended') = (hash = '')),
  CHECK ((state = 'paused') = (paused_why <> ''))
) STRICT;
CREATE UNIQUE INDEX iam_token_name ON iam_token(person, name) WHERE state <> 'ended';
CREATE TRIGGER iam_token_start BEFORE INSERT ON iam_token
WHEN NEW.state <> 'active' OR coalesce((SELECT state FROM iam_identity WHERE id = NEW.person), '') <> 'active'
BEGIN SELECT RAISE(ABORT, 'only an active person gets a token'); END;
CREATE TRIGGER iam_token_life BEFORE UPDATE OF state ON iam_token
WHEN OLD.state <> NEW.state AND (OLD.state || '>' || NEW.state) NOT IN ('active>paused','paused>active','active>ended','paused>ended')
BEGIN SELECT RAISE(ABORT, 'this change of a token is not allowed'); END;
-- What a token may do is never widened or made longer afterwards.
CREATE TRIGGER iam_token_fixed BEFORE UPDATE ON iam_token
WHEN NEW.id <> OLD.id OR NEW.person <> OLD.person OR NEW.rights <> OLD.rights OR NEW.networks <> OLD.networks OR NEW.until <> OLD.until
  OR NEW.created_at <> OLD.created_at OR NEW.parent <> OLD.parent OR (NEW.hash <> '' AND NEW.hash <> OLD.hash)
BEGIN SELECT RAISE(ABORT, 'a token is made or ended, never changed'); END;
CREATE TABLE iam_token_network (
  token TEXT NOT NULL REFERENCES iam_token(id) ON DELETE CASCADE, network TEXT NOT NULL, at TEXT NOT NULL, PRIMARY KEY (token, network)
) STRICT, WITHOUT ROWID;
-- Whoever is no longer active has no tokens either, whatever changed the state.
CREATE TRIGGER iam_identity_ends_tokens AFTER UPDATE OF state ON iam_identity WHEN NEW.state <> 'active'
BEGIN UPDATE iam_token SET state = 'ended', hash = '', paused_why = '', ended_at = strftime('%Y-%m-%dT%H:%M:%fZ','now'), ended_why = 'person'
  WHERE person = NEW.id AND state <> 'ended'; END;
`, `
-- A locked screen can be unlocked (IAM-07), and the age of a session is
-- measured with a clock that never jumps (IAM-08). born and active are 0 for
-- sessions from before this step; they go by created_at and seen_at.
CREATE TABLE iam_clock (one INTEGER PRIMARY KEY CHECK (one = 1), boot TEXT NOT NULL, up INTEGER NOT NULL, at INTEGER NOT NULL) STRICT;
ALTER TABLE iam_session ADD COLUMN born INTEGER NOT NULL DEFAULT 0;
ALTER TABLE iam_session ADD COLUMN active INTEGER NOT NULL DEFAULT 0;
ALTER TABLE iam_session ADD COLUMN locked_why TEXT NOT NULL DEFAULT '' CHECK (locked_why IN ('','person','idle','checks'));
ALTER TABLE iam_session ADD COLUMN display INTEGER NOT NULL DEFAULT 0 CHECK (display IN (0,1));
ALTER TABLE iam_session ADD COLUMN mark TEXT NOT NULL DEFAULT '';   -- iam_device.id of the browser
ALTER TABLE iam_device ADD COLUMN never_lock INTEGER NOT NULL DEFAULT 0 CHECK (never_lock IN (0,1));
DROP TRIGGER iam_session_life;
CREATE TRIGGER iam_session_life BEFORE UPDATE OF state ON iam_session
WHEN OLD.state <> NEW.state AND (OLD.state || '>' || NEW.state) NOT IN ('active>locked','locked>active','active>ended','locked>ended')
BEGIN SELECT RAISE(ABORT, 'this change of a session is not allowed'); END;
CREATE TRIGGER iam_session_born BEFORE UPDATE OF born ON iam_session WHEN OLD.born <> NEW.born
BEGIN SELECT RAISE(ABORT, 'a session never becomes younger'); END;
CREATE TRIGGER iam_session_display BEFORE UPDATE OF display ON iam_session WHEN OLD.display = 1 AND NEW.display = 0
BEGIN SELECT RAISE(ABORT, 'a display gets its rights back with a new sign-in only'); END;
-- Raised rights end with their session. A locked screen only hides them.
DROP TRIGGER iam_session_ends_raise;
CREATE TRIGGER iam_session_ends_raise AFTER UPDATE OF state ON iam_session WHEN NEW.state = 'ended'
BEGIN UPDATE iam_right SET ended_at = strftime('%Y-%m-%dT%H:%M:%fZ','now'), ended_why = 'removed' WHERE session = NEW.id AND ended_at = ''; END;
`, `
-- Everybody was signed out at once (IAM-17). What was paused is released one
-- by one; paused tokens are marked in their own table.
CREATE TABLE iam_emergency (
  id TEXT PRIMARY KEY, reason TEXT NOT NULL CHECK (length(reason) BETWEEN 1 AND 200), person TEXT NOT NULL, by_name TEXT NOT NULL, at TEXT NOT NULL,
  keep TEXT NOT NULL CHECK (keep IN ('session','nothing')), tokens TEXT NOT NULL CHECK (tokens IN ('pause','revoke')),
  numbers TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(numbers)), ended_at TEXT NOT NULL DEFAULT '', ended_by TEXT NOT NULL DEFAULT ''
) STRICT;
CREATE UNIQUE INDEX iam_emergency_one ON iam_emergency(ended_at) WHERE ended_at = '';
CREATE TABLE iam_paused (
  kind TEXT NOT NULL, id TEXT NOT NULL, name TEXT NOT NULL, at TEXT NOT NULL, PRIMARY KEY (kind, id)
) STRICT, WITHOUT ROWID;
ALTER TABLE iam_token ADD COLUMN missed_at TEXT NOT NULL DEFAULT '';   -- last use while it was paused

-- Notices about new devices (IAM-15). iam_place holds what was seen before.
CREATE TABLE iam_place (
  person TEXT NOT NULL REFERENCES iam_identity(id), browser TEXT NOT NULL, area TEXT NOT NULL, at TEXT NOT NULL, PRIMARY KEY (person, browser, area)
) STRICT, WITHOUT ROWID;
CREATE TABLE iam_news (
  id TEXT PRIMARY KEY, person TEXT NOT NULL REFERENCES iam_identity(id), session TEXT NOT NULL, method TEXT NOT NULL, factor TEXT NOT NULL,
  device TEXT NOT NULL, ip TEXT NOT NULL, mode TEXT NOT NULL, strong INTEGER NOT NULL CHECK (strong IN (0,1)), at TEXT NOT NULL,
  state TEXT NOT NULL DEFAULT 'open' CHECK (state IN ('open','mine','other')), answered_at TEXT NOT NULL DEFAULT '',
  sent TEXT NOT NULL CHECK (sent IN ('nowhere','waiting','sent','failed')), messages TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(messages))
) STRICT;
CREATE INDEX iam_news_person ON iam_news(person, at);
CREATE TRIGGER iam_news_life BEFORE UPDATE OF state ON iam_news WHEN OLD.state = 'other' AND NEW.state <> 'other'
BEGIN SELECT RAISE(ABORT, 'somebody else stays somebody else'); END;
-- A password that somebody else has used never counts again.
ALTER TABLE iam_password ADD COLUMN blocked INTEGER NOT NULL DEFAULT 0 CHECK (blocked IN (0,1));

-- NOVA moves to another address (IAM-16).
CREATE TABLE iam_move (
  id TEXT PRIMARY KEY, host TEXT NOT NULL, origin TEXT NOT NULL, old TEXT NOT NULL CHECK (json_valid(old)), ask TEXT NOT NULL CHECK (ask IN ('now','next')),
  state TEXT NOT NULL CHECK (state IN ('open','final','stopped')), by_name TEXT NOT NULL, at TEXT NOT NULL, ended_at TEXT NOT NULL DEFAULT '',
  closed TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(closed)), until TEXT NOT NULL DEFAULT ''   -- old passkeys are kept until then
) STRICT;
CREATE UNIQUE INDEX iam_move_one ON iam_move(state) WHERE state = 'open';
CREATE TABLE iam_move_link (
  id TEXT PRIMARY KEY, move TEXT NOT NULL REFERENCES iam_move(id), person TEXT NOT NULL REFERENCES iam_identity(id),
  token BLOB NOT NULL UNIQUE, by_name TEXT NOT NULL, at TEXT NOT NULL, until TEXT NOT NULL,
  state TEXT NOT NULL DEFAULT 'open' CHECK (state IN ('open','used','replaced'))
) STRICT;
CREATE UNIQUE INDEX iam_move_link_one ON iam_move_link(move, person) WHERE state = 'open';
CREATE TRIGGER iam_move_link_once BEFORE UPDATE OF state ON iam_move_link WHEN OLD.state <> 'open'
BEGIN SELECT RAISE(ABORT, 'a link works once'); END;
`, `
-- On encrypted ways the cookie has the prefix "__Host-". A session from before
-- (0) may keep its old cookie until it ends, a new one is never taken from it.
ALTER TABLE iam_session ADD COLUMN prefixed INTEGER NOT NULL DEFAULT 0 CHECK (prefixed IN (0,1));
`}
