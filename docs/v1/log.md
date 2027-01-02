# Logs (LOG-01, 03, 04, 05, 06, 07, 08)

App `logs` (`web/src/apps/logs`). Core: `internal/modules/log`. Reading: `internal/helper/log` for the system, `internal/worker/log` for files of the person, both with `internal/logline`. `openApp('logs', …)` understands `{view: 'views', open: id}` and `{view: 'files', add: path}`.

## State
| Feature | State | Missing |
|---|---|---|
| LOG-01 All logs in one view | complete | – |
| LOG-03 Search | complete | – |
| LOG-04 Structured entries | complete | – |
| LOG-05 Group errors | complete | – |
| LOG-06 Keep views | complete | the page of a project does not show the views with `home` yet (PRJ) |
| LOG-07 Add log files | complete | – |
| LOG-08 Rotate and limit | partly | the fitting rule is shown to copy, not written: the closed list of the helper has no action for it |

## Actions
| Action | Right | What |
|---|---|---|
| `logs.list` | `logs.read` | sources that the person may read, with keys such as `service:nginx.service`, `file:…`, `container:…`, `added:…`, `journal`, `kernel` |
| `logs.entry` | `logs.read` | `{source, pos, before, after, full?}` → an entry with its fields and neighbours |
| `logs.format`, `logs.source.set` | `logs.read` / `logs.manage` | tries a format; keeps format, time zone and "never rotate" of a source |
| `logs.errors`, `.get`, `.set`, `.split`, `.tell`, `.tell.set` | `logs.read` | groups with state `open`, `seen`, `solved`; a solved one that returns is open again |
| `logs.views`, `.open`, `.versions`, `.save`, `.back`, `.remove`, `.restore` | `logs.read` | a view opens with the rights of the person who opens it (`LOG-06-E1`) |
| `logs.files.find`, `.look`, `.add`, `.change`, `.remove`, `.restore` | `logs.manage` | a file or a pattern; removing forgets the source and leaves the file |
| `logs.storage`, `.noisy`, `.rule` | `logs.manage` | size, growth, what is written most, the proposal |

Streams: `logs.view` (up to 20 sources live, in the order of time), `logs.search` (the whole present state each time; equal searches share one run), besides `logs.follow`.
Search language: words, `"exact words"`, `-without`, `field:value`, `field>=500`, `path:/api*`, one `/pattern/`.
"Make an alert from this search" opens the form of a rule in Alerts with the search filled in.

For other modules (`core.Use[*log.Module](k, "log")`, `watch.go`): `MayWatch(c, Wanted)` checks sources, search and right; `Past` counts what a search would have found; `Watch` repeats a search and returns only a number, never a line.
Settings: `log.keep-logs`, `log.size-for-each-source`.

## Records of Core
`log_group`, `log_sample`, `log_hour`, `log_mark`, `log_tell` (errors), `log_view`, `log_view_version`, `log_added`, `log_meta`, `log_flow`, `log_flood`, `log_pattern`, `log_find`. Samples are kept after secrets were hidden.

## Operations
Privileged helper: `log.sources`, `log.follow`, `log.search`, `log.around`, `log.look`; all read only. An added file is opened without following links at any part of its path. Worker: the same without `log.sources`, and `log.find`.

## Untrusted content
Lines are shown as text: control characters are made visible. Secrets are hidden before a line is compared with a search, so nobody can guess one by searching. Patterns run with Go's `regexp`, whose time grows only with the length of the text.
