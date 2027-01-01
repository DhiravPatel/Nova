package ins

// profileStep is the third step of the records: how NOVA is reached (INS-06).
// The tunnel has no row, because it is always open.
const profileStep = `
CREATE TABLE ins_profile (
  id TEXT PRIMARY KEY,
  state TEXT NOT NULL CHECK (state IN ('preparing','ready','trying','active','kept','closed','failed')),
  data TEXT NOT NULL,                        -- the choices and what came of them, without secrets
  key BLOB,                                  -- of the certificate in a private network, sealed
  at TEXT NOT NULL, ended_at TEXT NOT NULL DEFAULT ''
) STRICT;
CREATE UNIQUE INDEX ins_profile_active ON ins_profile(state) WHERE state = 'active';
CREATE UNIQUE INDEX ins_profile_open ON ins_profile((1)) WHERE state IN ('preparing','ready','trying');
CREATE TABLE ins_authority (id INTEGER PRIMARY KEY CHECK (id = 1), chain TEXT NOT NULL, key BLOB NOT NULL) STRICT;
`
