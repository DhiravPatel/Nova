# Terminal and editor (TRM, EDT)

Written from the code: `internal/modules/{trm,edt}`, `internal/worker/{trm,edt}`, `cmd/nova/keeper.go`, `cmd/nova-keeper`,
`web/src/apps/{terminal,editor}`, `web/src/shared/terminal`. Paths are `safefs.Name` as in `api-files.md`.

## Shells

Every shell has a process of its own, the keeper. It owns the pty and the saved output, listens on a socket in the person's runtime folder and
accepts only the same account. State and output are in `~/.local/state/nova/shells/<id>` (0700). The worker remembers nothing: after a start it reads
these folders. **Packaging:** put `nova-keeper` beside `nova` (1.2 to 1.6 MB of own memory per idle shell; without it `nova keeper` runs with 3.2 MB).
The unit of the worker needs `KillMode=process`.

| Action (`terminal.use`) | Input → answer |
|---|---|
| `terminal.choices` | → `{home, shells[], shell, root, savedLines, keepMs, limit, prefs}`; `root`: the account becomes root without a password |
| `terminal.setPrefs` | `{askBeforePasting?: several-lines\|always\|never, copyOnSelect?, fontSize?: 8…32}` → prefs |
| `terminal.open` | `{folder?, project?, shell?, plain?, name?, cols?, rows?}` → `Info`; `plain` leaves out the start files |
| `terminal.list` | → `{shells: Info[], limit}`; ended ones stay for a day |
| `terminal.rename` | `{id, name}` → `Info`; empty: automatic name |
| `terminal.close` | `{id}` → `Info`: the part was closed. The shell ends after ten minutes, unless a program runs or somebody attaches |
| `terminal.end` | `{id, name}` → `Info`; Disrupt, confirmed with `name` |
| `terminal.attach` (stream) | `{id, client, from?, cols, rows, visible}`, see below |
| `terminal.picture` (up) | `{id, type}` + picture → `{path, insert, size}` |
| `terminal.arrangements` | → `[{name, tabs: Part[]}]`; `Part = {folder, name?}` or `{split: right\|below, ratio, a, b}` |
| `terminal.arrangement.save` / `.remove` | `{name, tabs}` / `{name}` → the arrangement; at most 16 parts and 50 arrangements |

`Info = {id, account, shell, folder, project?, name?, program, busy, cols, rows, viewers, startedAt, activeAt, endsAt?, overdue?, state: running|ended,
endedAt?, exitCode?, signal?, reason?}`. `reason`: `exit`, `person`, `closed`, `idle`, `memory`, `start`, `stopped`, `restart`, `vanished`.

Events: `terminal.opened`, `terminal.detached {program, busy}`, `terminal.closed {reason, program, exitCode}`. Neither these nor the audit contain
anything that was typed or printed. Refusals: `TRM-01-E1` (no login shell), `TRM-01-E2` (limit), `TRM-NO-PLACE` (no room for the files of a shell), `TRM-START` (the shell
did not start), `TRM-MANY` (too many arrangements).
Settings: `trm.keep-unattended-shells`, `trm.saved-lines`, `trm.shells-per-person`; personal: `trm.ask-before-pasting`, `trm.font-and-size`,
`trm.copy-on-select`. PRJ may offer `"prj.shell"` with `ShellOf(c, project) (folder, env, err)`.

### The stream

Binary frames, first byte is the kind:

| Kind | Content |
|---|---|
| 0 | position (u64, big endian) and up to 32 KB of bytes; output downwards, input upwards |
| 1 | JSON: `{attached: {from, live, inputAt, reset, info}}`, `{info}`, `{inputAt}` or `{skipped}` (bytes that are no longer kept) |
| 2 | sequences that prepare the screen for the next position; they do not count |

Control messages upwards: `{ack: position}`, `{resize: {cols, rows}}`, `{visible}`. `client` is a random name of the view. Input is counted per
client, so after a break the browser sends everything after `inputAt` again and nothing arrives twice. `from` is the first missing byte of output.
At most 256 KB are on their way to a viewer. A program waits for viewers that are looking, but not for one that makes no progress. The size is the
smallest one of all visible views.

### For other applications

`@/shared/terminal` is the only thing to import: `<TerminalScreen id label active visible prefs onNew onClose … ref>`, `useChoices()`, `shellName()`.
Open the shell with `wish('terminal.open')`. Or open the application: `openApp('terminal', {folder | shell | project | list: true})`.

## Editor

| Action | Input → answer |
|---|---|
| `editor.open` | `{path, encoding?, raw?}` → `File`; `text` up to 1 MB, larger ones through `editor.text`, `viewer: true` above the limit; `EDT-01-E1` not text |
| `editor.text` (down) | `{path, encoding, raw?, version}` → UTF-8 with `\n` |
| `editor.tree` | `{path}` (empty: home) → `{path, entries: [{name, folder?, link?, heavy?, special?}], total, writable}` |
| `editor.files` | `{path}` → `{files[], partial?, left}`; `left`: heavy folders left out |
| `editor.slice` | `{path, at, bytes?, encoding}` → `{text, from, to, size, version, sum, writable, lineEnds?, exact}` |
| `editor.find` | `{path, encoding, text, at, ignoreCase?}` or `{…, line}` → `{found, at, bytes?, lines?}` |
| `editor.watch` (stream) | `{files: [{path, version}]}` → `{path, version, size, modifiedAt, writable}` or `{path, gone}` |
| `editor.save` (up, `files.write`) | `{path, base, encoding, bom?, lineEnds, size, draft?}` + text → `Saved`; `base` empty: the file must not exist |
| `editor.splice` (up) | `{path, version, from, to, sum, encoding, lineEnds, size}` + text → `Saved`; changes one piece of a large file |
| `editor.prefs` / `editor.setPrefs` | `{automaticSaving: off\|after-pause\|when-leaving, tidy: on\|off\|project, largest}` |
| `editor.drafts` | → `[{id, path, base, encoding, bom?, lineEnds, size, rev, updatedAt, discardedAt?}]`, only the own ones |
| `editor.draft.store` (up) | `{id, path, base, encoding, bom?, lineEnds, size, rev}` + text → `{rev}`; an older `rev` never replaces a newer one |
| `editor.draft.text` (down), `.discard`, `.restore` | `{id}`; discarded ones can be restored for a day |

`File = {path, target?, size, version, modifiedAt, mode, owner, writable, encoding, bom?, lineEnds, sure, exact, style?, viewer?, text?}`. `version` is the
SHA-256 of the content. `sure: false`: the encoding was guessed. `exact: false`: some characters could not be written back as they were; the file is only shown.
`Saved = {path, version, size, modifiedAt, created?, same?, copy?, lineEnds?}`. Saving writes a new file beside the old one, syncs it and renames it; mode,
owner, links and line ends stay. Where that is impossible it writes in place and leaves a `copy`.

Refusals: `EDT-02-E1` changed elsewhere (`data.version, size, modifiedAt` or `data.gone`), `EDT-EXISTS`, `EDT-02-E2` not writable, `EDT-02-E3` no room,
`EDT-ENCODING` (a character does not exist in this encoding), `EDT-LARGE-FIXED` (large file of somebody else),
`EDT-BUSY` (it is written all the time), `EDT-01-E2` too large (413), `INCOMPLETE`, `EDT-03-E2` no room for drafts, `EDT-DRAFT-DAMAGED`. Event `file.saved {path, size, version, by}`.
Settings: personal `edt.automatic-saving`, `edt.format-when-saving`; `edt.largest-file-for-full-editing`.

Drafts are encrypted on the server (AES-256-GCM through `internal/seal`) and live 30 days; the browser has a second copy in IndexedDB.
Open the editor with `openApp('editor', {path, line?, col?})` or `{root}` for a folder.
