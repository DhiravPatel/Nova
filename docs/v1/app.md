# App store
Scope: APP-01 to APP-04. Why it works as it does: `decisions/store.md`. Extensions (APP-05 to 09) are not part of 1.0.

## State
| Feature | State | Missing |
|---|---|---|
| APP-01 Look through the store | partly | 16 applications instead of the 100 of the specification. Memory was measured at rest and in a trial of half a minute, not after a typical hour. Only arm64 was tried |
| APP-02 Install | complete | An address was never connected to a real domain. Applications that want rights over the server are shown and not installed |
| APP-03 Update | complete | – |
| APP-04 Remove | complete | Backups of an application that was removed for good cannot be brought back through the store |

## Packages
`internal/modules/app` (Core), `internal/modules/app/shelf` (the list and its check, also for `tools/release`), `internal/worker/app` (loads the list, because Core has no network), `web/src/apps/store`.

It uses `ctr` (stacks, volumes), `prj` (a project of its own), `scr`, `dom`, `bkp/plans`. Each offers small functions in a file `forapps.go` (`plans/apps.go`).

## Actions
| Action | Input | Answer |
|---|---|---|
| `store.list` | `text`, `all` | cards; `hidden`: how many do not fit; age and origin of the list |
| `store.entry` | `entry` | everything about one, with its file, images and a free name |
| `store.list.update`, `store.list.import` | –; `text` | a newer signed list (`server.settings`) |
| `store.install` | `entry`, `version`, `name`, `project`, `address`, `anyway` | `app`, `job` |
| `store.retry`, `store.discard` | `app`, `name` | job; only for one that did not become ready |
| `store.setup.done` | `app` | the first account exists |
| `store.publish`, `store.private` | `app`, `name`, `address` | job |
| `store.installed`, `store.get` | `app` | state, parts, newer version, former states |
| `store.file`, `store.file.set` | `app`, `name`, `file`, `mark` | the own changes; job |
| `store.update.look`, `store.update` | `app`, `name`, `version`, `file` | what is new, conflicts; job |
| `store.update.back` | `app`, `name`, `copy` | job |
| `store.follow` | `app`, `follow` (`tell`, `small`, `window`) | |
| `store.copies`, `store.restore` | `app`, `name`, `copy` | backups of BKP; job |
| `store.data`, then the stream `store.data.fetch` | `app`, `name`; `pass` | a pass for one download within two minutes; a tar archive |
| `store.remove.look`, `store.remove` | `app`, `name`, `data` (`keep`, `export`, `delete`), `keepAddress`, `keepSecrets`, `anyway` | every part with its size; job: what is gone, what stayed and why |
| `store.kept.back`, `store.kept.remove` | `app`, `name` | job; – |

Errors that ask something: `APP-ROOM` (`anyway`), `APP-02-E1` (retry or discard), `APP-02-E2` (rights), `APP-CONFLICT` (`file`), `APP-04-E1` (`anyway`), `APP-EXPORT` (save first).

Events: `app.installed`, `app.updated` (`result`: `done`, `reversed`, `back`), `app.removed`.

Setting: `app.automatic-updates-of-applications`, for new installations.

## Records
- `app_installed`: one record for each application as JSON: description, file as offered and as it runs, names of volumes, former states, who and when. Passwords are not in it, only the identities of the secrets.
- `app_list`: the signed list that was brought in. Its signature is checked again at every start.
- `app_snap`: copies for reading that are not removed yet.

## Broker operations
New: `volumes.pack` and `volumes.unpack` (a whole volume as an archive, by `internal/broker/looker/pack.go`), and `same` at `volumes.copy`. Everything else goes through the stacks of CTR.

## A new application or version
1. Folder `internal/modules/app/shelf/entries/<id>`: `entry.json` and one Compose file for each version. Images with version **and** digest, read from the registry and never typed.
2. `go test ./internal/modules/app/shelf` refuses what the store does not allow.
3. Try it: `GOOS=linux go test -c ./internal/modules/app`, then as root on a machine with Docker `NOVA_APPS=<id> ./app.test -test.v -test.run RealEntries`. The printed line goes into `checked`. An image that keeps folders in volumes without a name fails here, because nobody would copy or remove them: name them as volumes, or use `tmpfs`. PrivateBin is not in the list for this reason, its `/run` allows neither.
4. Raise `serial` and `day` in `list.json`. Signing: `operations/release-keys.md`.

`NOVA_APPS_LIFE=1 … -test.run RealLife` takes one application with a database through its whole life. It needs about six minutes.
