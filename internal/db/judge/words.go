package judge

import (
	"strings"

	"github.com/nova-desktop/nova/internal/db"
)

func set(words string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(words) {
		m[w] = true
	}
	return m
}

// effect of statements that need no closer look. final cannot be taken back.
type effect struct {
	changes string
	final   bool
}

var simplePostgres = map[string]effect{
	"vacuum": {Structure, true}, "reindex": {Structure, true}, "cluster": {Structure, true}, "repack": {Structure, true},
	"checkpoint": {Settings, true}, "refresh": {Structure, false}, "comment": {Structure, false}, "security": {Structure, false},
	"import": {Structure, false}, "reassign": {Accounts, false}, "lock": {Locks, false},
	"listen": {Settings, false}, "unlisten": {Settings, false}, "notify": {Settings, false}, "load": {Settings, true},
	"do": {Unknown, false}, "call": {Unknown, false}, "prepare": {Unknown, false}, "execute": {Unknown, false}, "deallocate": {Settings, true},
	"declare": {Unknown, false}, "fetch": {Unknown, false}, "move": {Unknown, false}, "close": {Unknown, false},
}

var simpleMySQL = map[string]effect{
	"optimize": {Structure, true}, "repair": {Structure, true}, "check": {Structure, true}, "checksum": {Structure, true},
	"lock": {Locks, true}, "unlock": {Locks, true}, "use": {Settings, true}, "load": {Rows, true}, "import": {Structure, true},
	"flush": {Settings, true}, "reset": {Settings, true}, "purge": {Settings, true}, "kill": {Settings, true}, "shutdown": {Settings, true}, "restart": {Settings, true},
	"install": {Structure, true}, "uninstall": {Structure, true}, "change": {Settings, true}, "stop": {Settings, true},
	"do": {Unknown, true}, "call": {Unknown, true}, "prepare": {Unknown, true}, "execute": {Unknown, true}, "deallocate": {Unknown, true}, "handler": {Unknown, true},
}

var simpleLite = map[string]effect{
	"vacuum": {Structure, true}, "reindex": {Structure, false}, "attach": {Settings, true}, "detach": {Settings, true},
}

// objects of create, alter and drop.
var objects = set(`table view index database schema function procedure routine aggregate trigger event role user group
	sequence type domain extension tablespace server policy rule publication subscription language collation conversion cast
	operator statistics system owned privileges package plugin instance access transform library`)

// bodies have semicolons of their own.
var bodies = set("trigger procedure function event package block")

// startsAfter are words behind which a statement of a body begins.
var startsAfter = set("begin then else do loop repeat row deterministic sql data invoker definer")

var accountObjects = set("role user group privileges policy")

// lossObjects hold data.
var lossObjects = set("table database schema owned tablespace")

// singleObjects of PostgreSQL that no step can take back.
var singleObjects = set("database tablespace system subscription")

// kept are what ALTER TABLE … DROP can remove without losing data.
var kept = set("constraint index key primary foreign default not check identity expression")

var explained = set("select with values table insert update delete replace merge")
var explainWords = set("analyze analyse verbose query plan")

// protected settings decide what NOVA relies on: that a session only reads,
// who it is, when a step ends and how a text is cut into tokens.
var protected = set(`default_transaction_read_only transaction_read_only tx_read_only read_only super_read_only query_only
	role authorization session_authorization session_replication_role
	standard_conforming_strings backslash_quote client_encoding sql_mode character_set_client character_set_connection
	autocommit completion_type sql_log_bin sql_log_off sql_safe_updates idle_in_transaction_session_timeout transaction_timeout`)

// fileSettings name files that the server writes, or libraries it loads.
var fileSettings = set("general_log_file slow_query_log_file log_error init_file init_connect secure_file_priv local_infile dynamic_library_path")

// pragmasRead only answer. The second list does so without a value.
var pragmasRead = set(`table_info table_xinfo table_list index_list index_info index_xinfo foreign_key_list foreign_key_check
	database_list collation_list function_list module_list pragma_list compile_options integrity_check quick_check`)
var pragmasAsk = set(`user_version application_id schema_version page_count page_size max_page_count freelist_count journal_mode encoding
	cache_size cache_spill foreign_keys synchronous auto_vacuum busy_timeout query_only recursive_triggers data_version
	locking_mode mmap_size temp_store secure_delete journal_size_limit wal_autocheckpoint automatic_index
	defer_foreign_keys ignore_check_constraints trusted_schema writable_schema legacy_alter_table threads analysis_limit`)

// pragmasSet are harmless with a value. All others can damage the file.
var pragmasSet = set(`user_version application_id foreign_keys cache_size cache_spill defer_foreign_keys recursive_triggers busy_timeout
	case_sensitive_like automatic_index analysis_limit optimize threads reverse_unordered_selects incremental_vacuum shrink_memory wal_checkpoint`)

var fileFunctions = set(`load_extension readfile writefile edit fts3_tokenizer load_file
	pg_read_file pg_read_binary_file pg_stat_file lo_import lo_export`)

// loudFunctions reach further than a read-only step, or run a text.
var loudFunctions = set(`nextval setval get_lock release_lock release_all_locks sys_exec sys_eval
	query_to_xml query_to_xmlschema query_to_xml_and_xmlschema ts_stat txid_current`)
var loudPrefixes = []string{"dblink", "lo_", "pg_file_", "group_replication_", "keyring_", "audit_log_", "asynchronous_connection_"}

// quietFunctions are the only functions with pg_ that count as reading: most
// others stop sessions, move slots or read files.
var quietFunctions = set(`pg_typeof pg_sleep pg_backend_pid pg_is_in_recovery pg_postmaster_start_time pg_conf_load_time pg_blocking_pids
	pg_encoding_to_char pg_char_to_encoding pg_column_compression pg_collation_for pg_input_is_valid pg_input_error_info
	pg_current_wal_lsn pg_last_wal_receive_lsn pg_last_wal_replay_lsn pg_wal_lsn_diff pg_last_xact_replay_timestamp
	pg_describe_object pg_identify_object pg_my_temp_schema pg_options_to_table pg_show_all_settings pg_timezone_names`)

func quiet(low string) bool {
	return quietFunctions[low] || strings.HasPrefix(low, "pg_get_") || strings.HasPrefix(low, "pg_stat_get_") || strings.HasPrefix(low, "pg_size_") ||
		strings.HasSuffix(low, "_size") || strings.HasSuffix(low, "_is_visible")
}

// noNames are words of a condition that are no columns. A missing one makes a
// condition look as if it depended on the row, so the list is generous.
var noNames = set(`and or not xor is in like ilike rlike regexp glob match between exists any some all case when then else end null true
	false unknown isnull notnull similar to escape distinct from at zone array row binary div mod sounds member of against collate
	symmetric asymmetric operator with without precision varying for using as interval default over filter within on
	current_date current_time current_timestamp localtime localtimestamp current_user session_user current_role current_catalog
	current_schema utc_date utc_time utc_timestamp select where`)

// converted are the types of CONVERT in MySQL.
var converted = set("signed unsigned char nchar date datetime time year decimal json float double real")

// noName tells whether a word is no column. user is a function only in PostgreSQL, elsewhere a usual column.
func noName(kind, low string) bool {
	return noNames[low] || kind == db.Postgres && (low == "user" || low == "system_user")
}

// clauses cannot be names of tables where they stand.
var clauses = set("where set from using values select as on table into join left right inner outer cross natural full straight_join returning order limit group having union when")

// notAlias are words that may follow a table and are not its other name.
var notAlias = set(`where set from using on join left right inner outer cross natural full straight_join returning order limit
	partition use force ignore index indexed not tablesample for group having union values select default when lateral window`)
