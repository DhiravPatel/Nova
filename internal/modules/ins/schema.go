package ins

// The life cycle "Server claim" has one row. The database refuses every change
// that the specification does not name, and a claim without an Owner.
var steps = []string{`
CREATE TABLE ins_claim (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  state TEXT NOT NULL CHECK (state IN ('unclaimed','code-issued','claimed','reset-requested')),
  code BLOB,                                 -- SHA-256 of the enrolment code (98 random bits)
  wrong INTEGER NOT NULL DEFAULT 0 CHECK (wrong BETWEEN 0 AND 5),
  created_at TEXT NOT NULL DEFAULT '', expires_at TEXT NOT NULL DEFAULT '',
  account TEXT NOT NULL DEFAULT '',          -- Linux account that asked for the code
  person TEXT NOT NULL DEFAULT '',           -- Owner who gets new sign-in methods
  ownership INTEGER NOT NULL DEFAULT 0 CHECK (ownership IN (0,1)),
  claimed_at TEXT NOT NULL DEFAULT '',
  CHECK (state <> 'code-issued' OR code IS NOT NULL),
  CHECK (state IN ('code-issued','reset-requested') OR code IS NULL),
  CHECK ((state = 'reset-requested') = (person <> ''))
) STRICT;
INSERT INTO ins_claim (id, state) VALUES (1, 'unclaimed');
CREATE TRIGGER ins_claim_life BEFORE UPDATE OF state ON ins_claim
WHEN OLD.state <> NEW.state AND (OLD.state || '>' || NEW.state) NOT IN
  ('unclaimed>code-issued','code-issued>unclaimed','code-issued>claimed','claimed>reset-requested','reset-requested>claimed')
BEGIN SELECT RAISE(ABORT, 'this change of the claim is not allowed'); END;
CREATE TRIGGER ins_claim_owner BEFORE UPDATE OF state ON ins_claim
WHEN NEW.state = 'claimed' AND OLD.state <> 'claimed' AND NOT EXISTS (SELECT 1 FROM iam_owner)
BEGIN SELECT RAISE(ABORT, 'a claimed server has an Owner'); END;
CREATE TRIGGER ins_claim_code BEFORE UPDATE OF state ON ins_claim
WHEN NEW.state = 'claimed' AND OLD.state <> 'claimed' AND OLD.code IS NULL
BEGIN SELECT RAISE(ABORT, 'only a code opens the way to a claim'); END;
CREATE TRIGGER ins_claim_stays BEFORE DELETE ON ins_claim BEGIN SELECT RAISE(ABORT, 'the claim stays'); END;

CREATE TABLE ins_welcome (
  person TEXT PRIMARY KEY, choice TEXT NOT NULL CHECK (choice IN ('','sample','repository','look')),
  done TEXT NOT NULL, project TEXT NOT NULL, hidden INTEGER NOT NULL CHECK (hidden IN (0,1)), changed_at TEXT NOT NULL
) STRICT;
CREATE TABLE ins_connection (
  id INTEGER PRIMARY KEY CHECK (id = 1), address TEXT NOT NULL, ssh_port INTEGER NOT NULL CHECK (ssh_port BETWEEN 1 AND 65535)
) STRICT;
`, foundStep, profileStep}
