# Databases: one part carries, Core writes and judges

**Where the connections live.** Core has no contact with the network (chapter 2.2), yet databases are reached by it. The role `nova data` therefore holds the connections: own account `nova-data` without rights, started by its socket, answers only Core's account, ends after a minute without a session. It knows no records, no master key, no people and no tickets, and writes no statement: `internal/db/wire` carries what Core sends. It is not the sender, because the sender may reach the internet and must never reach this server, and here it is the other way round. SQLite files are opened by the worker with the rights of the person, over the same protocol (`internal/db`).

**A session is one stream.** If the window, Core or the part goes away, the connection closes and the database takes back what was not final. Nobody has to clean up.

**An open step ends by itself.** After two minutes without a decision it is taken back (DBS-08). The clock runs where the connection is, so it also holds if Core is stuck. A statement or a confirmation that comes later is refused and never runs outside of the step.

**What reads is proven by the database.** `internal/db/judge` takes a statement apart; it does not search for words. Because no analysis can see into a function, a statement that is judged as reading runs in a read-only step. If the database then refuses it, it was a change after all, and safe mode begins. The levels are: *only reading* (the whole session is read-only), *check first* (a change is counted, run in an open step and made final by a person), *free*.

**Values never become text.** Statements of NOVA have placeholders; `Statement.Shown` is only for reading. Named inputs of people (`:name`) become placeholders too. Several statements are split and run one by one; the drivers refuse two in one message.

**No offset.** Pages continue after the last row shown. Without a unique key there is no editing and paging counts, with a hint.

**Passwords** are secrets of the whole server in SCR (`Keep`). They go from there into one session and are in no answer, no history and no record. History keeps the text of a statement with its literal values covered.

**Installing** is a named operation of the Engine Broker (container) or of the Privileged Helper (system service) with a closed list of kinds, versions and settings. The port is bound to 127.0.0.1 and nothing can choose another address (DBS-R4). Copies are made and read back by the database's own tools with fixed arguments in the same places.

**Explorers for Redis, Valkey and MongoDB** are DBS-17 and 18 and belong to 1.x. Until then these are found, installed, watched as containers or services and handed to a project, and no window for their content is shown.

**A database in a backup is named by its place** (the container or service, and its name in the server), not by a connection. So its copies stay together when a connection is removed or a container is created anew. If it does not run at the time of a copy, that part fails and says so (BKP-03-E1); it is not left out in silence.

**A restored database never lands on the present one.** It is loaded under another name and entered in `dbs_restored`. Comparing walks through the old state by its key and looks up the same rows in the present one, so it needs little memory for any size. Rows come back through the same way as changes by hand, with a copy for taking them back. A missing table is made from the description that would also undo its removal.

**Exchanging is one step of the database.** PostgreSQL renames both databases in one transaction. The first renaming locks the name, so nobody new can enter, while the sessions that are there are ended; programs connect again. Rights and settings that belong to the database itself are in no dump and are carried over before. MySQL has no renaming of databases, so all tables of both sides move in one `RENAME TABLE`. Views and procedures stay those of today. Triggers would forbid it, so NOVA refuses then. The notice page during an exchange (BKP-08-T04) comes with DEP.

**The test of a copy loads it** under the name `nova_try_…` up to 2 GB, counts its tables and removes it. The name is noted before, so a crash leaves nothing for ever. Larger copies are read and compared as files only.

**Uploaded dumps are not loaded.** A file of `pg_dump` or `mysqldump` can hold any statement and would run with the rights of the server's administrator. NOVA says so and names the program that made it.

**What the judge does not see.** A `DO` block, a function or a view of one's own can change a setting of the session (a direct change of `pg_settings` is refused). So `internal/db/wire/settings.go` looks at the settings the tokenizer needs again, sets them back or ends the session, and a reading step is fixed as read-only by its first statement. A condition that is always true but names a column shows only by its count. For joins in MySQL, `MERGE` and a writing `WITH` there is no count beforehand, so the open step decides. Tables of the engine MyISAM cannot take back a step, and the judge does not know the engine. Covering of personal columns applies to browsing, comparing and exporting tables, not to the results of typed queries.
