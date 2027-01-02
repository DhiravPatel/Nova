# Files and disks (FIL, STO)

Written from the code: `internal/modules/{fil,sto}`, `internal/worker/{fil,sto,safefs}`, `internal/helper/sto`. Exact shapes:
`internal/worker/fil/filapi/api.go`, `internal/worker/sto/stoapi/api.go`, `web/src/apps/{files,disks}/types.ts`.

## Names are bytes

Linux allows every byte in a name except `/` and NUL. In JSON a name or path is a string in which a byte that is not valid UTF-8 is written as
U+0000 and two lowercase hexadecimal digits (`"old\u0000ff"` is `old` + byte 0xFF). A real NUL cannot occur, so this loses nothing.
Send names back exactly as they came. Show them only through `safefs.Name.Display()` or `display()` in `apps/files/names.ts`.
Paths are absolute, without `.`, `..` and empty parts; anything else is `INVALID`.

Everything runs in the Session Worker under the person's Linux account. For work with files in the worker use `internal/worker/safefs` (see its `doc.go`).

## Looking (`files.read`)

| Action | Input → answer |
|---|---|
| `files.folder` (stream) | `Listing` → `{page}` first (perhaps `partial`), then `{changes: {put: Entry[], gone: Name[]}}`, `{reload: true}` (too much changed) or `{polling: "limit"\|"system"}` (changes come with a delay) |
| `files.list` | `Listing` → `Page` |
| `files.places` | → `[{path, kind: home\|root\|disk\|project, disk?}]` |
| `files.stat` | `{path}` → `Entry` with details |
| `files.measure` | `{paths}` → `Measured`: files, folders, bytes, used, largest (3), mounts, secrets, heavy, unreadable, openBy, protected, partial?, network? |
| `files.prefs` | → `{hidden, usual?: Prefs, pictures?: Prefs}` |
| `files.prefs.set` | `{kind: usual\|pictures, view: list\|grid\|columns, sort, descending, mixed}` or `{hidden: bool}` (setting `fil.hidden-files`) |
| `files.preview` | `{path, limit?, offset?, encoding?}` → `Entry` + `{is, type, text?, encoding?, certain?, offset?, end?, more?, items?, openedBy?}`; at most 4 MB at once |
| `files.reveal` | the same, with the values of a secret; recorded |
| `files.follow` (stream) | `{path, from}` → `{text, size, reset?}` |

`Listing = {path, sort?: name|size|date|kind, descending?, mixed?, hidden?, filter?, foldersOnly?, limit? (up to 5000), after?: Cursor}`.
`Page = {path, entries, next?: Cursor, total, hiddenCount, owner, group, mode, writable, disk?, partial?, slow?}`. Hand `next` back as `after`; a cursor needs no memory on the server.
`Entry = {name, kind: file|folder|link|fifo|socket|device, size, modifiedAt, mode, owner, group, locked?, readOnly?, protected?, target?, targetKind?, mount?, version}`.
`is`: text, image, archive, empty, secret (values covered), binary, folder, special. Only text and PNG, JPEG, GIF, WebP and similar pictures are ever shown; SVG and HTML come as text.

Refusals: `FIL-01-E1` (403, `data.owner/group/mode`), `FIL-01-E2` (404, `data.parent` = nearest folder that exists).

## Downloads: `GET /api/v1/down/{action}?input=…`

`files.view {path}` shows a picture inline. `files.download {paths, format?: zip|tar, leaveOut?: ("dependencies"|"builds")[]}` sends one file as it is, everything else as an archive that is packed while it is sent.
Links are stored as links. What could not be read or changed meanwhile is named in a text file inside the archive.
A single file has an `ETag` and answers `Range: bytes=N-` (with `If-Range`) with 206. Other range forms get the whole file; archives begin again.

## Changing (`files.write`; most answers have `undo?`, an id for `files.undo`)

| Action | Input → answer |
|---|---|
| `files.create` | `{folder, name, kind: folder\|file\|template, template?: readme\|gitignore\|env}` → `{path, kind, hidden, entry, undo}`; slashes in `name` make the folders between; `FIL-03-E1`, `FIL-03-E2` |
| `files.rename.plan` | `{folder, names, pattern}` → `[{from, to, problem?: same\|duplicate\|taken\|invalid, suggestion?, inUse?}]`; `pattern = {mode: replace\|text\|counter\|date, find, with, text, behind, start, digits, keepEnding, ignoreCase}` |
| `files.rename` | `{folder, items: [{from, to}], pattern?}` → `{count, undo}`; up to 10,000, chains and circles are safe; `FIL-06-E1` |
| `files.transfer.plan` | `{paths, to, move}` → `{conflicts, instant, files, bytes, free, partial?, network?}` |
| `files.transfer` | `{paths, to, move, conflict?: skip\|keepBoth\|replace\|merge, inside?, verify?}` → `Job` (kind `files.transfer`); `FIL-NAMES-TAKEN` (`data.conflicts`), `FIL-07-E1` (`data.need/free`), `FIL-INTO-ITSELF`. Result: `{items, files, bytes, skipped, left, leftCount, new, undo?, stopped?}` |
| `files.transfer.unfinished`, `.continue {id}`, `.discard {id}` | copies that were stopped or interrupted, for 24 hours |
| `files.trash` | `{paths}` → `{entries, left, openBy, undo}`; `FIL-08-E1`, `FIL-NO-TRASH` |
| `files.trash.list` | → `{entries: [{id, root, path, kind, size, owner, group, mode, deletedAt}], roots, partial?, keepDays, percent}`; size −1: still counting |
| `files.trash.restore` | `{entries: [{id, root}], conflict?, createFolder?, to?}` → `{paths, left, undo}`; `FIL-08-E2`, `FIL-NAMES-TAKEN` |
| `files.undo {id}`, `files.undo.list` | takes back create, rename, copy, move, trash, restore and upload for 30 days, also after a restart; never touches something else that has taken the name |

`files.delete`: identity check and typed name: of the item, or of the folder that holds several items.

| Action | Input → answer |
|---|---|
| `files.delete` (`files.delete`, fresh) | `{paths}` → `Job` (kind `files.delete`). Protected folders are refused in the worker. Links are not followed, other disks inside stay. Result: `{files, freed, gone, left, leftCount, mounts, stopped?}` |
| `files.trash.empty` (the same) | `{entries?}` → `Job`; the name to type is `trash` |

## Uploads (`files.write`)

1. `files.upload.check {folder, paths, bytes}` → `{conflicts, free}`. Paths are relative to the folder.
2. `files.upload.begin {folder, files, bytes, largest, conflict: skip|keepBoth|replace|ask, keepTimes?}` → `{id, pieceSize, job}`.
3. Small files: `POST /api/v1/up/files.upload.pack?input={"upload":id}`. The body holds for each file a length of four bytes (big endian), then that many
   bytes of JSON `{path, size, sha256, modifiedAt?, folder?}`, then the content; at most 5000 files. Answer: `{files: [{path, state: done|skipped|damaged|conflict|failed, reason?}], full?}`.
   Large files: `POST /api/v1/up/files.upload.piece?input={"upload","path","size","index","sha256"}` with 8 MB (8,388,608 bytes) each, several at a time, in any order.
   Then `files.upload.finish {upload, path, size, sha256, modifiedAt?}`; `sha256` is the checksum of the raw checksums of all pieces, one after the other.
4. `files.upload.end {upload}` → `{folder, files, bytes, skipped, paths, undo}`. `files.upload.cancel {upload}` removes the unfinished parts.

After a break `files.upload.state {upload, paths}` → `[{path, state: none|partial|done|skipped|failed, have?: number[]}]` tells what is missing. An upload can be continued for 24 hours, also after a restart.
Refusals: `FIL-04-E2` (507, disk full; everything finished stays), `FIL-04-E3` (422, damaged, `data.pieces?`), `FIL-UPLOAD-LIMIT`, `FIL-NO-UPLOAD`.
A finished file appears under its name in one step, never partly.

## Events of FIL

`file.created {path, kind}`, `file.uploaded {folder, count, size}`, `file.downloaded {paths, size}`, `file.renamed {items: [{from, to}], count}`, `file.moved {from, to, count, copy}`,
`file.trashed {paths, count, entries}`, `file.deleted {paths, count, freed}`. Object: `{kind: "file", id: path, name}`. Modules get all of them with `by`; a browser only gets those of its own person. Lists end after 100 names.

Settings: `fil.hidden-files` (personal), `fil.trash-keeping-time`, `fil.trash-size`, `fil.largest-upload`.
Open the application with `openApp('files', {path})`, `{path, show: name}` for a preview, `{tab: 'trash'|'transfers'}`, or `openObject({kind: 'file'|'folder', id: path})`.

## Disks

| Action | Permission, class | Input → answer |
|---|---|---|
| `disks.list` | `storage.read` | `{days?: 7–90}` → `{disks: Disk[], unmounted, reserve: {possible, size, want}, warnAt, warnDays}` |
| `disks.map.start` | `storage.read` | `{path}` → `Job` (kind `disks.map`), one at a time for each person |
| `disks.map` | `storage.read` | `{path}` → `{state: none\|running\|done, job?, at?, since?, tree, files, folders, unread, unreadPaths, otherDisks, used?, crowded, done}`; also unfinished |
| `disks.rescue` | `storage.clean`, View | `{mount?}` → `{disk, open, reserve, reserveHere, gains, writers}` |
| `disks.reserve.release` | `storage.clean`, Change | `{}`; only from 98 percent (`STO-NOT-FULL`, `STO-NO-RESERVE`) |
| `disks.clean` | `storage.clean`, Critical, fresh | `{mount, ids}` → `{freed, files, left, done}`; the name to type is the mount |
| `disks.devices`, `.add`, `.mount`, `.unmount`, `.grow`, `.swap`, `.cleanup.look`, `.cleanup.run` | see `docs/v1/sto.md` | adding, enlarging, swap, guided clean-up |
| `disks.hold` | `storage.clean`, Disrupt | `{pid, start, name, hold}` pauses a program of the own account, or lets it go on |

`Disk = {id, device, label?, mount, also?, type, kind, model?, system, readOnly, total, used, free, reserved, files, filesFree, silent?, health: {state, errors}, percent, forecast: {days, perDay, fullAt?, inDays?}, noMoreFiles?, emergency?, warn?, held: [{program, pid, size}]}`.
An area of `tree` is `{name, kind: folder|file|rest, size, files, newestAt, label?, growth?, inside?}`. `used - tree.size` is what the account could not see.

Events: `disk.filling` and `disk.emergency` `{disk, mount, percent, free, day}`, said once for each crossing. `emergency` adds `cause` and `first`.
Settings: `sto.warn-at` (percent), `sto.warn-days`, `sto.weekly-clean-up`. Open with `openApp('disks', {path})` or `{tab: 'map'|'rescue'|'clean'|'swap'}`.

### For other modules in Core

```go
u, ok := core.Use[sto.Usage](k, "sto.usage")
u.Disks(ctx)          // []sto.Disk, at most ten minutes old
u.For(ctx, path)      // the disk that holds a path
```

Helper operations: `sto.disks` (read), `sto.reserve-release`, `sto.reserve-build` (the others: `docs/v1/sto.md`). These three take no input; the reserve is `emergency-reserve` in the state folder, 200 MB or 2 percent of the disk.
