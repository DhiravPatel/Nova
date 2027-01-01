package prm

var steps = []string{`
CREATE TABLE prm_invitation (
  id TEXT PRIMARY KEY,
  token BLOB UNIQUE,                         -- SHA-256 of the secret in the link; only an open one has it
  state TEXT NOT NULL CHECK (state IN ('open','expired','withdrawn','declined','accepted')),
  name TEXT NOT NULL, email TEXT NOT NULL, role TEXT NOT NULL, scope TEXT NOT NULL, except_for TEXT NOT NULL, access_until TEXT NOT NULL,
  how TEXT NOT NULL CHECK (how IN ('new','existing','none')), account TEXT NOT NULL,
  created_at TEXT NOT NULL, until TEXT NOT NULL, opened_at TEXT NOT NULL DEFAULT '', ended_at TEXT NOT NULL DEFAULT '',
  by_id TEXT NOT NULL, by_name TEXT NOT NULL, person TEXT NOT NULL DEFAULT '',
  CHECK ((state = 'open') = (token IS NOT NULL)),
  CHECK ((state = 'accepted') = (person <> ''))
) STRICT;
CREATE TRIGGER prm_invitation_once BEFORE UPDATE ON prm_invitation
WHEN OLD.state IN ('accepted','declined')
BEGIN SELECT RAISE(ABORT, 'an invitation works once'); END;

CREATE TABLE prm_request (
  id TEXT PRIMARY KEY, person TEXT NOT NULL, permission TEXT NOT NULL, object TEXT NOT NULL, hours INTEGER NOT NULL CHECK (hours BETWEEN 0 AND 720),
  reason TEXT NOT NULL, action TEXT NOT NULL, back TEXT NOT NULL, at TEXT NOT NULL, reminded TEXT NOT NULL DEFAULT '',
  state TEXT NOT NULL DEFAULT 'open' CHECK (state IN ('open','granted','declined','expired','withdrawn')),
  answered_by TEXT NOT NULL DEFAULT '', answered_name TEXT NOT NULL DEFAULT '', answered_at TEXT NOT NULL DEFAULT '', note TEXT NOT NULL DEFAULT '',
  until TEXT NOT NULL DEFAULT '', access TEXT NOT NULL DEFAULT '',
  CHECK (answered_by = '' OR answered_by <> person)
) STRICT;
CREATE INDEX prm_request_person ON prm_request(person, state);
CREATE TRIGGER prm_request_life BEFORE UPDATE OF state ON prm_request WHEN OLD.state <> 'open'
BEGIN SELECT RAISE(ABORT, 'a request is answered once'); END;

CREATE TABLE prm_offer (
  id TEXT PRIMARY KEY, giver TEXT NOT NULL, giver_name TEXT NOT NULL, taker TEXT NOT NULL, taker_name TEXT NOT NULL,
  how TEXT NOT NULL CHECK (how IN ('add','replace')), role TEXT NOT NULL CHECK (role IN ('','Administrator','Viewer')),
  at TEXT NOT NULL, until TEXT NOT NULL, ended_at TEXT NOT NULL DEFAULT '',
  state TEXT NOT NULL DEFAULT 'open' CHECK (state IN ('open','accepted','declined','withdrawn','expired')),
  CHECK (giver <> taker)
) STRICT;
CREATE UNIQUE INDEX prm_offer_open ON prm_offer(taker) WHERE state = 'open';
CREATE TRIGGER prm_offer_life BEFORE UPDATE OF state ON prm_offer WHEN OLD.state <> 'open'
BEGIN SELECT RAISE(ABORT, 'an offer is answered once'); END;

-- Grants that the update to scopes left as wide as they are, until somebody
-- has looked at them.
CREATE TABLE prm_review (
  access TEXT PRIMARY KEY, why TEXT NOT NULL CHECK (why IN ('no-projects','guest')), at TEXT NOT NULL,
  seen_by TEXT NOT NULL DEFAULT '', seen_at TEXT NOT NULL DEFAULT ''
) STRICT;
-- Accounts that NOVA has locked, with the end that they had before.
CREATE TABLE prm_lock (account TEXT PRIMARY KEY, person TEXT NOT NULL, until INTEGER NOT NULL, at TEXT NOT NULL) STRICT;
CREATE TABLE prm_done (what TEXT PRIMARY KEY, at TEXT NOT NULL) STRICT;
`}
