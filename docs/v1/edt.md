# Code editor (EDT-04 to 09, 12, 14, 15, 17, 18)

App `editor` (`web/src/apps/editor`). Core: `internal/modules/edt`. Worker: `internal/worker/edt`. `openApp('editor', …)` understands `{root}`, `{path}`, `{files, on, layout}`, `{find: true}`, `{panel: 'problems'|'tasks', task}`, `{preview}`. Reasons: `docs/decisions/editor.md`.

## State
| Feature | State | Missing |
|---|---|---|
| EDT-04 Search and replace | complete | – |
| EDT-05 Jump to files, symbols, definitions | complete | without a language helper a definition is a match of text, and the page says so |
| EDT-06 Smart help | complete | – |
| EDT-07 Problems in one list | complete | – |
| EDT-08 Format and check | partly | "format when saving" is remembered for each project in this browser only |
| EDT-09 Arrange editors and tabs | complete | – |
| EDT-12 Settings files with a safety net | partly | explaining and completing entries of settings files is not built |
| EDT-14 Preview | complete | – |
| EDT-15 Settings and keys | complete | – |
| EDT-17 Desktop editor | complete | tried only with the links, never with a real desktop editor |
| EDT-18 Project tasks | complete | – |

## Actions
| Action | Right | Input → answer |
|---|---|---|
| `editor.replacements`, `editor.replace`, `.replace.undo`, `editor.apply` | `files.read` / `files.write` | replacing keeps a safety point; files that changed in the meantime are left as they are (`EDT-04-E1`) |
| `editor.symbols`, `.outline`, `.define` | `files.read` | `{path, …}` |
| `editor.place` | `files.read` | `{path}` → project and trust |
| `editor.trust` | `editor.helpers` | `{path, trusted}`, for folders outside of projects |
| `editor.helpers`, `.helper.install`, `.helper.choose` | `files.read` / `editor.helpers` | what is offered, with the memory it needs |
| `editor.format`, `editor.check` | `files.write` / `files.read` | uses the tools of the project; needs trust |
| `editor.output.read` | `files.read` | `{path, lines}` → places with mistakes in any output |
| `editor.config.take` | `files.elevated`, critical, fresh identity | `{path, service, kept, version, watch}` → job; reverses a change that does harm (`EDT-12-E2`) |
| `editor.style`, `.style.save` | signed in | `{path?, here?, values}` |
| `editor.picture`, `editor.desktop` | `files.read` / `projects.read` | – |
| `editor.tasks`, `.task.start`, `.task.stop`, `.task.save`, `.task.remove` | `projects.read` / `projects.run` | `{project, task, anyway?}` |

Streams: `editor.search`, `editor.help` (one language helper), `editor.task.follow`, `editor.task.changes`, besides those of the Alpha.
Events: `editor.helper-stopped`, `project.replaced`, `project.task-finished`, `config.changed`.
Settings: `edt.language-helpers`, `edt.helper-memory`, `edt.stop-idle-helpers-after`, `edt.trust-new-projects`, `edt.format-when-saving`, `edt.automatic-saving`, `edt.largest-file-for-full-editing`.

## Records of Core
`edt_places` (trust and choice for a folder), `edt_style`, `edt_tasks` (own tasks), `edt_drafts`.

## Operations
Worker: `edit.*`, `help.*`, `task.*`. Privileged helper: none of its own. Protected files go through `files.elevated.*` (FIL-13); `editor.config.take` uses `fil.restore` and `svc.control`, which exist, and refuses services that could lock everybody out: for those the safety timer of Services is the way.

## Untrusted content
Nothing of a folder runs before it is trusted: no helper, formatter, checker or task. Text from helpers and tools is shown as text. Links for desktop editors and entries for SSH accept only names that pass a strict rule.
