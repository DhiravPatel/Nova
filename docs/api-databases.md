# Databases: actions

Module `internal/modules/dbs`, app `web/src/apps/databases`. Reasons and limits: `decisions/databases.md`. Shapes marked `dialect.X` are in `internal/db/dialect/shapes.go`, `db.X` in `internal/db/db.go`; a cell is `null`, a string, or `{text, binary?, size?}`. "job" means that the answer is a job. Lists are never null.

## Overview and connections (DBS-01, DBS-02)

`Connection = {id, name, kind, version, number, via: network|file, host, port, database, user, tls, tunnel: {host, port, user} | null, project, projectName, label: production|test|own, level: read|check|free, ask, refuseDrop, refuseAll, account: read|normal|admin|unknown, state: works|failing|unknown, failure, checkedAt, bytes, lastBackup, found, installed, by, support: supported|ending|ended, supportUntil, stage}`. No password ever; `installed` is the id of the database that NOVA set up. `stage` true: only reading, copying, moving (MySQL 8.0).

`Found = {id, kind, version, where: container|service|file, name, port, addresses[], open, project, projectName, bytes, path, engine, container, backupCopy, connection, support, supportUntil, access[{project, projectName, env, name, user, database, host, port}]}`; `open` = published to every address; `access` are variables of the project that hold an address, without passwords; `connection` = the id of a connection that already leads there.

| Action | Permission | Input → answer |
|---|---|---|
| `databases.overview` | read | → `{connections[], found[], engine?, projects[], limits: {connections, ask, rows, timeoutMs, hide, exportRows}}` |
| `databases.find` | read | `{}` → `{found[], partial[]}`, looks anew |
| `databases.take` | connect | `{text}` → `{kind, host, port, database, user, tls, hasPassword, options[]}`: a pasted line taken apart. The browser keeps the line and sends it as `line` |
| `databases.test` | connect | `ConnectIn` → `{steps[], hello?, failure?: Fault, hostKey?, certificate?, fingerprint?, account, advice[]}` |
| `databases.connect` | connect | `ConnectIn = {connection?, name, kind, host, port, database, user, password?, line?, from?: {project, env, name}, tls, ca?, tunnel?: {host, port, user, password?, key?, hostKey}, project?, label, anyway?}` → `{connection}`; empty secrets of an existing one stay |
| `databases.admit` | connect + accounts, Critical | `{found, rights: read\|write\|admin, name, label, project?}` → `{connection}`: an own account through the server (DBS-01-E1) |
| `databases.forget`, `databases.forget.back` | connect | `{connection}` |
| `databases.safety` | settings, Critical | `{connection, name, level, ask, refuseDrop, refuseAll, label}` |

## Structure and rows (DBS-04, DBS-05)

| Action | Permission | Input → answer |
|---|---|---|
| `databases.structure` | read | `{connection, system?, fresh?, search?, kind?, sort?: name\|size\|changed, after?, limit?}` → `{objects[], schemas[], total, more, hidden, readAt, changed}`; `changed`: the structure is a new one |
| `databases.table` | read | `{connection, schema, name}` → `dialect.Table` + `personal[]` (columns) |
| `databases.rows` | read | `{connection, schema, name, mark?, filters[], sort[], rows, after?, back?, offset?, uncover?}` → `{columns[], rows[][], next?, prev?, covered[], estimate, noIndex, mark, tookMs}` |
| `databases.uncover` | export | `{connection, schema, name, columns[]}` → `{}`; recorded; from then on `uncover: true` works for ten minutes |
| `databases.count` | read | `{connection, schema, name, filters[]}` → `{count}` |
| `databases.value` | read | `{connection, schema, name, key{}, column, uncover?}` → `{value, type, class}` |

## Changing rows (DBS-06)

`Change = dialect.Change`.

| Action | Permission | Input → answer |
|---|---|---|
| `databases.draft` | write | `{connection, schema, name}` → `{changes[], at?}` |
| `databases.draft.set` | write, quiet | `{connection, schema, name, changes[]}`; empty removes it |
| `databases.changes.look` | write | `{connection, schema, name, changes[]}` → `{statements[{shown}], problems[{change, column, code, message}], copy, production}` |
| `databases.changes.write` | write | `{connection, schema, name, mark, changes[], copy?}` → `{changed, copy?, rows[]}`; all or nothing. Fault DBS-06-E1 carries `conflicts[{change, now{}}]`, DBS-06-E2 `change, column` |
| `databases.copies` | write | `{connection}` → `{copies[{id, schema, name, at, by, rows, until, why, undone}]}` |
| `databases.copies.back` | write | `{connection, copy}` → `{changed}` |

## Queries and safe mode (DBS-07, DBS-08)

A query window has a `window` id chosen by the browser and a connection of its own. Stream `databases.query` (permission query): `{connection, window, text, values{}, rows?, timeoutMs?, pass?, reason?}`. Messages, in this order for each statement:

- `{statement: {index, count, line, start, end, verb, reads}}`
- `{expect: {rows}}` the count beforehand, for changes
- `{columns[]}`, then `{rows[][]}` in portions
- `{done: {rows, affected, cut, tookMs}}`
- `{open: {affected, expected, differs, until, verb, targets[], blocks}}` the change waits for a decision; later statements of the text are not run. The stream ends here; `databases.step` goes on
- `{failed: Fault, line, position}` ends it. DBS-07-E1 carries `near`.

Ending the stream stops the statement in the database.

| Action | Permission | Input → answer |
|---|---|---|
| `databases.step` | query | `{connection, window, keep: bool}` → `{kept}`; `keep` needs `databases.write` or `databases.structure`. After two minutes it is taken back: fault DBS-EXPIRED |
| `databases.window` | query | `{connection, window}` → `{open?, blocks}`: state, and who waits for this window |
| `databases.window.close` | query, quiet | `{window}` |
| `databases.allow` | query, Destroy | `{connection, text, name, reason}` → `{pass}`: once, for exactly this text, for ten minutes. `name` is the table that is typed. Offered after DBS-08-E1 / DBS-REFUSED when `allow` in its data is true |
| `databases.inputs` | query | `{connection, text}` → `{inputs[], statements[{line, verb, reads, targets[], noCondition, reversible}]}` |
| `databases.history` | query | `{connection?, search?, before?}` → `{entries[{id, at, connection, text, verb, rows, tookMs, state, failure?}], more}`; own ones only, values covered |
| `databases.history.clear` | query | `{}` |
| `databases.words` | query | `{connection}` → `{schemas[], tables[{schema, name, columns[]}]}` for completion, cut at 5,000 tables |

## Saved queries (DBS-09)

`Saved = {id, name, description, connection, project, text?, inputs[{name, title, kind: text|number|date|choice|row, options[], example, from?: {schema, table, column, show}}], visible: me|project|everyone, runsAs: viewer|author, show: table|number|chart, chart?, keepMin, by, mine, broken?, version, changedAt}`; `text` only for those with `databases.query`.

`databases.saved {project?}` → `{queries[]}`, `databases.saved.set`, `.remove`, `.remove.back`, `.versions {query}`, `.versions.back {query, version}`; stream `databases.saved.run {query, values{}, window}` answers like `databases.query`, only for reading if `runsAs` is `author`.

## Structure changes (DBS-11)

| Action | Permission | Input → answer |
|---|---|---|
| `databases.edit.look` | structure | `{connection, schema, name, edits[]}` (`dialect.Edit`) → `{steps[], misfits[{edit, rows, message}], seconds, blocks, users[], now, then, files?: {tool, folder}}` |
| `databases.edit` | structure, Critical | `{connection, schema, name, edits[], mark, long?}` → job; object is the table. Copy before anything is removed |
| `databases.edit.file` | structure | the same → `{path}`: written as a step file of the project |

## Accounts (DBS-12), own computer (DBS-20)

| Action | Permission | Input → answer |
|---|---|---|
| `databases.accounts` | accounts | `{connection}` → `{accounts[], admin}` |
| `databases.account.make` | accounts, Critical | `{connection, name, grant: dialect.Grant, until?, keepFor?: {project, env, variable}}` → `{secret?, password?}`; the password is shown once if it goes nowhere |
| `databases.account.grant` | accounts, Critical | `{connection, name, host?, grant}` |
| `databases.account.password` | accounts, Critical | `{connection, name, host?, anyway?}` → `{password?, change?}`; DBS-12-E2 names the users and points to SCR |
| `databases.account.lock` | accounts, Critical | `{connection, name, host?, lock}` |
| `databases.account.remove` | accounts, Critical | `{connection, name, host?, to?}`; DBS-12-E1 with `owns`; `to` takes its objects |
| `databases.home` | connect | `{connection}` → `{open, address, port, ssh: {host, port, account}, account?, until?, clients[], tunnel}` |
| `databases.home.make` | connect, Change | `{connection, rights: read\|write, days?}` → `{user, password, …}` shown once; ends with the person |
| `databases.home.end` | connect | `{connection}` |
| `databases.home.test` | connect | `{connection}` → `{arrived}`: whether a session of this account was seen |

## Data in and out (DBS-13, DBS-14)

`Format = {kind: csv|xlsx|json|sql|copy, separator?, quote?, charset?, header?, sheet?, dates?: dmy|mdy|ymd, decimal?}`.

| Action | Permission | Input → answer |
|---|---|---|
| `databases.import.upload` | write | HTTP up `{connection, name, size}` → `{file}`; kept for a day |
| `databases.import.look` | write | `{connection, file \| path, format?, sheet?}` → `{format, columns[{name, type, class, examples[], empty, ambiguous?: {what: dates\|decimal, example, readings[{as, value}]}}], rows[][] (100), lines?, exact, bad[{line, reason}], sheets[], backRows, statements?: {count, exact, verbs, first[], final, refused[]}}` |
| `databases.import` | write, Critical | `{connection, file \| path, format, schema, name, make?: Column[], map{file column: table column}, exists: skip\|replace\|stop, badLines: refuse\|leave}` → job `{rows, skipped, rejected, statements?, file?, copy?, unread[]}`; object is the table, and for SQL files the connection, whose name is then `name`. A new table also needs `databases.structure`. DBS-13-E1 with `rejected`, `lines`, `file`, `reasons[]`, `exist?`; DBS-UNSURE if dates or decimals can be read in two ways. Copies made by `pg_dump` or `mysqldump` are refused (DBS-COPY-WHOLE) |
| `databases.import.rejected` | write | HTTP down `{file}` |
| `databases.import.back` | write | `{connection, copy}` → `{changed}` |
| `databases.export.look` | export | `{connection, schema, name, columns?, filters[], text?}` → `{rows, exact, bytes, personal[], limit, tooMany, approval}`; `limit` -1 means none; `approval` is false until approvals exist (PRM). A query takes no columns, filters or sort |
| `databases.export` | export | HTTP down `{connection, schema?, name?, text?, values?, columns?, filters[], sort[], format, cover: bool}` |
| `databases.export.file` | export | the same + `{folder, file}` → job `{rows, bytes, path, personal, lost}`; written by the worker of the person |

## Health and ending (DBS-15, DBS-16)

| Action | Permission | Input → answer |
|---|---|---|
| `databases.health` | read | `{connection, hours}` → `{state: healthy\|watch\|bad\|unknown, says[{sign, level, value, usual?, limit?, table?}], now: dialect.Health, series[{at, connections, hit, bytes, perSecond, waiting, dead}], slow[], slowKnown, small, growsPerDay}` |
| `databases.activity` | read | `{connection}` → `{list: Activity[], chains[{head, waiting[]}]}`, every two seconds while the page is open; an entry also has `nova, mine` |
| `databases.end` | control, Disrupt | `{connection, id, user, how: query\|connection}` → `{ended, undoing, waiting}`; object is `#<id>` |

## SQLite files (DBS-21)

| Action | Permission | Input → answer |
|---|---|---|
| `databases.file.open` | read | `{path, write?}` → `{connection, look: {path, bytes, modifiedAt, owner, writable, missing, network, used}}`: a connection of the person that lasts as long as its window; every action above works with it as far as the kind allows |
| `databases.file.check`, `.copy`, `.rescue` | read | `{path, to?}` → job `{ok, problems[]}`, `{path, size}`, `{path, size, tables[{name, rows, lost}], left[]}` |

## Installing (DBS-03)

`databases.offer` (create) → `{engine?, kinds[{kind, name, versions[{version, until, ending}], needsMB}], freeMB, totalMB, freeBytes, slowDisk?, service[kinds]}`.
`databases.install` (create) `{kind, version, how: container|service, name, size: small|normal|large, project?, variable?, port?, extensions[]}` → job `{connection, variable?, plan?}`.
`databases.remove` (create, Critical) `{connection, name, data: bool}`; the data are a separate question.

## Restoring (BKP-08)

Built in `internal/modules/dbs` (`places.go`, `restored.go`, `compare.go`); the plans carry the bytes (`internal/modules/bkp/plans/databases.go`). Reading needs `backups.read` for the list and `backups.restore` for contents. `name` is always the name of the original database.

| Action | Risk | In → out |
|---|---|---|
| `backups.database.copies` | View | `{connection \| database}` → `{database, name, kind, version, ways[], copies[{copy, name, at, version, bytes, tested?}], restored[], free}`; `free` is -1 if not known |
| `backups.database.restore` | Critical | `{connection \| database, name, copy, how: beside\|exchange\|tables, tables[{schema, name}], structure?}` → job `{restored, tables[]}` |
| `backups.database.compare` | View | `{restored}` → `{restored, tables[{schema, name, state: both\|only-then\|only-now, then, now, exact}], onlyThen[], onlyNow[]}` |
| `backups.database.rows` | View | `{restored, schema, table, after?}` → `{columns[], key[], rows[], changed[{key, old, now}], covered[], looked, next[], differs}`; go on with `next` until it is empty |
| `backups.database.bring` | Disrupt | `{restored, name, schema, table, keys[]?, what: missing\|all}` → job `{schema, table, made, rows, changed, copies[]}`; `databases.copies.back` takes it back |
| `backups.database.exchange` | Critical | `{restored, name, to: restored\|original}` → the restored one |
| `backups.database.discard` | Critical | `{restored, name}` |
| `backups.database.file` | Critical | `{connection \| database, name, copy}` → `{pass}`: opens the download once, for this session, within a minute |
| `backups.database.fetch` | View, download | `{pass}` → `{name, size}`, then the bytes as the program of the database made them; `BKP-PASS` if the pass is used up |

A restored one: `{id, database, state: beside\|exchanged, original, other, connection?, copy, moment, structure?, at, by, until?, bytes, seconds, notes[]}`. After an exchange `other` is the replaced database; it is removed at `until`, a week later.

| Kind | Beside | Exchange | Rows and tables | Structure only | File |
|---|---|---|---|---|---|
| PostgreSQL | yes | names, in one step | yes | yes | yes |
| MySQL, MariaDB | yes | tables, in one step; not with triggers | yes | no | yes |
| MongoDB | yes | no | no | no | yes |
| Valkey, Redis | no | no | no | no | yes |

Faults: `BKP-08-E1` (space), `BKP-08-E2` (newer version or another kind), `BKP-TRIGGERS`, `BKP-TABLE-ALONE`, `BKP-EXCHANGED`, `BKP-EMPTY`, `BKP-GONE`, `BKP-OTHER`, `DBS-ELSEWHERE` (the database runs on another machine).
