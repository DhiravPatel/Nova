package trm

// more holds the tables of history, profiles, other machines, elevated shells
// and parts of output for colleagues.
const more = `
ALTER TABLE trm_shells ADD COLUMN rang INTEGER NOT NULL DEFAULT 0;
CREATE TABLE trm_past (person TEXT PRIMARY KEY, sealed BLOB NOT NULL) STRICT, WITHOUT ROWID;
CREATE TABLE trm_profiles (
  id TEXT PRIMARY KEY, person TEXT NOT NULL, project TEXT NOT NULL, name TEXT NOT NULL, body TEXT NOT NULL,
  version INTEGER NOT NULL, changed_at TEXT NOT NULL, removed_at TEXT NOT NULL DEFAULT ''
) STRICT, WITHOUT ROWID;
CREATE INDEX trm_profiles_person ON trm_profiles(person);
CREATE TABLE trm_profile_versions (
  profile TEXT NOT NULL, version INTEGER NOT NULL, body TEXT NOT NULL, name TEXT NOT NULL, project TEXT NOT NULL, at TEXT NOT NULL,
  PRIMARY KEY (profile, version)
) STRICT, WITHOUT ROWID;
CREATE TABLE trm_profile_looks (person TEXT NOT NULL, profile TEXT NOT NULL, look TEXT NOT NULL, PRIMARY KEY (person, profile)) STRICT, WITHOUT ROWID;
CREATE TABLE trm_profile_seen (person TEXT NOT NULL, profile TEXT NOT NULL, mark TEXT NOT NULL, PRIMARY KEY (person, profile)) STRICT, WITHOUT ROWID;
CREATE TABLE trm_connections (
  id TEXT PRIMARY KEY, person TEXT NOT NULL, name TEXT NOT NULL, body TEXT NOT NULL, used_at TEXT NOT NULL
) STRICT, WITHOUT ROWID;
CREATE INDEX trm_connections_person ON trm_connections(person);
CREATE TABLE trm_ssh_keys (
  id TEXT PRIMARY KEY, person TEXT NOT NULL, name TEXT NOT NULL, type TEXT NOT NULL, public TEXT NOT NULL, secret TEXT NOT NULL, made_at TEXT NOT NULL
) STRICT, WITHOUT ROWID;
CREATE TABLE trm_raised (
  id TEXT PRIMARY KEY, person TEXT NOT NULL, account TEXT NOT NULL, reason TEXT NOT NULL, session TEXT NOT NULL, borrowed TEXT NOT NULL,
  started_at TEXT NOT NULL, ended_at TEXT NOT NULL DEFAULT '', recorded INTEGER NOT NULL,
  position INTEGER NOT NULL DEFAULT 0, size INTEGER NOT NULL DEFAULT 0, cut INTEGER NOT NULL DEFAULT 0
) STRICT, WITHOUT ROWID;
CREATE TABLE trm_shares (
  id TEXT PRIMARY KEY, person TEXT NOT NULL, title TEXT NOT NULL, project TEXT NOT NULL, sealed BLOB NOT NULL,
  made_at TEXT NOT NULL, until TEXT NOT NULL
) STRICT, WITHOUT ROWID;
`
