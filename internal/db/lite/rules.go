package lite

import (
	"strings"

	"modernc.org/libc"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/nova-desktop/nova/internal/db"
)

func set(words string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(words) {
		m[w] = true
	}
	return m
}

// Settings (PRAGMA) that a statement of a person may use. All others can
// damage the file, lock the application out or lead to other files.
var (
	// only answer, also with a value
	pragmaTells = set(`table_info table_xinfo table_list index_list index_info index_xinfo foreign_key_list foreign_key_check
		database_list collation_list function_list module_list pragma_list compile_options integrity_check quick_check`)
	// only answer without a value
	pragmaAsks = set(`user_version application_id schema_version page_count page_size max_page_count freelist_count journal_mode encoding
		cache_size cache_spill foreign_keys synchronous auto_vacuum busy_timeout query_only recursive_triggers data_version
		locking_mode mmap_size temp_store secure_delete journal_size_limit wal_autocheckpoint automatic_index
		defer_foreign_keys ignore_check_constraints trusted_schema writable_schema legacy_alter_table threads analysis_limit`)
	// also change something, where writing is allowed
	pragmaSets = set(`user_version application_id foreign_keys cache_size cache_spill defer_foreign_keys recursive_triggers
		case_sensitive_like automatic_index analysis_limit optimize threads reverse_unordered_selects incremental_vacuum shrink_memory
		wal_checkpoint legacy_alter_table`)
	fileFunctions = set("load_extension readfile writefile edit fts3_tokenizer")
)

// Actions that change nothing in the file.
var reading = map[int32]bool{
	sqlite3.SQLITE_SELECT: true, sqlite3.SQLITE_READ: true, sqlite3.SQLITE_FUNCTION: true, sqlite3.SQLITE_RECURSIVE: true,
	sqlite3.SQLITE_TRANSACTION: true, sqlite3.SQLITE_SAVEPOINT: true, sqlite3.SQLITE_PRAGMA: true,
}

// rule is asked by the library for every part of a statement, also inside
// views and triggers. It returns the class of a refusal.
func (c *conn) rule(action int32, a, b uintptr) string {
	if c.readOnly && !reading[action] {
		return db.FailReadOnly
	}
	switch action {
	case sqlite3.SQLITE_ATTACH:
		// VACUUM attaches a file without a name. Everything else would be
		// another file.
		if !c.vacuum || a == 0 || libc.GoString(a) != "" {
			return db.FailDenied
		}
	case sqlite3.SQLITE_DETACH:
		if !c.vacuum {
			return db.FailDenied
		}
	case sqlite3.SQLITE_FUNCTION:
		if fileFunctions[strings.ToLower(libc.GoString(b))] {
			return db.FailDenied
		}
	case sqlite3.SQLITE_PRAGMA:
		n := strings.ToLower(libc.GoString(a))
		switch {
		case pragmaTells[n], b == 0 && pragmaAsks[n]:
		case c.readOnly && pragmaSets[n]:
			return db.FailReadOnly
		case !pragmaSets[n]:
			return db.FailDenied
		}
	}
	return ""
}
