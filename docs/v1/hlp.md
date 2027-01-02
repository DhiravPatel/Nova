# Help (HLP-01, 02, 05, 06, 07, 08, 09)

Everything that help says is part of the program. It opens no connection, has no operation of the helper and no stream. Decisions: `docs/decisions/help.md`.

## State
| Feature | State | Missing |
|---|---|---|
| HLP-01 Show the command | complete for questions and success notices | the audit log does not offer it at its entries yet (one line, see below) |
| HLP-02 Window explained | complete | windows of extensions: there are none yet |
| HLP-05 Search help | complete | the manual exists only in English, and the page says so |
| HLP-06 Look up an error | complete | the Log Center does not offer it beside entries yet (one line); AIA does not exist yet |
| HLP-07 How much is shown | partly | the first run does not ask for the view (one line) |
| HLP-08 Report a problem | complete as a file | the public list, the address for holes and its key are not decided (`place` in `report.go`); until then only the file is offered, and nobody can be shown a confidential address |
| HLP-09 What is new | complete | `data/news.json` is empty until a version after 1.0 exists |

Tried on a Mac in `nova dev` with a browser. Not tested: an installed package, a real screen reader, a real phone, a real update.

## Actions
| Action | Feature | Right | Note |
|---|---|---|---|
| `hlp.state` | HLP-07 | signed in | general view, windows with their own, learning mode, actions with a counterpart in the terminal |
| `hlp.view.set {window, view}` | HLP-07 | signed in | without `window` the general view; with an empty `view` a window follows it again. Answers `before` for the undo. Recorded |
| `hlp.command {action, input, name}` | HLP-01 | signed in | lines, their words with a meaning, what NOVA does differently. Runs nothing, looks nothing up |
| `hlp.search {text, app}` | HLP-05 | signed in | articles, settings, commands of Linux, and the certain answer. `HLP-05-E1` is in `says`, with close words |
| `hlp.contents`, `hlp.article {id}` | HLP-05 | signed in | values of settings are filled in; server settings only for those who may see them |
| `hlp.error {text, app}` | HLP-06 | signed in | number or message; `before` shows the own past, or everybody's with `audit.read`. `HLP-06-E1` is in `says`, with the known words |
| `hlp.report.prepare {kind, did, expected, happened, code, module}` | HLP-08 | signed in | the finished text, cleaned; stores nothing |
| `hlp.report.attach {name}` | HLP-08 | `server.settings` | the text of a package of UPD-10, cleaned once more. Recorded |
| `hlp.news {modules}`, `hlp.news.seen` | HLP-09 | signed in | at most three points; seen ones never return by themselves |

Settings, all personal: `hlp.learning-mode`, `hlp.view`, `hlp.news-after-updates`. Records: `hlp_view` (person, window, view), `hlp_seen` (person, version). Used: `search`, `upd.facts`, `server.look`. None of these actions is offered to programs.

## Where the texts are
| What | Where |
|---|---|
| Articles | `internal/modules/hlp/manual/*.md`; the form is described in `manual.go` |
| Explanation of a window | `web/src/apps/<id>/help.json`, beside the application |
| Own error numbers | `data/codes.json`, collected from the code by `go run ./tools/helpcodes`; better words in `data/own.txt`; the rest from the specification |
| Messages of other programs | `data/messages-*.txt`, `data/programs.txt` |
| Commands of Linux, words that mean the same | `data/linux.txt`, `data/words.txt` |
| Commands behind actions | `commands.go` |

Links in texts: `app:`, `do:app/command`, `article:`, `setting:`, `error:`; values `{value:setting}` and `{keys:command}`.

## What keeps the texts true
- `TestTheManualIsTrue`: every application, command, setting, error, article, role, shortcut and every label in bold exists in the product.
- `TestEveryWindowIsExplained`, `TestExplanationsNameWhatExists`: every application has `help.json` and an article; marks, tasks and links lead somewhere.
- `TestCommandsBelongToActions`: every command belongs to an action, and every field it reads is a field of the real input.
- `TestTheNumbersAreUpToDate`: every number in the code has a page. After a new one: `go run ./tools/helpcodes`.

They compare names, not meaning: whether a sentence is still right after a change is for the person who changes the feature.

## For other modules
- A new application needs `web/src/apps/<id>/help.json` and `manual/<id>.md`, otherwise the tests fail.
- Audit log, at an entry: `<CommandBehind action={e.action} input={{}} name={e.object.name} />` from `@/ui`.
- Log Center, at a line: `openHelp({ error: text })` from `@/sdk`.
- Recovery codes: `openHelp({ article: 'lost-device' })`. Explanation of a right: `openHelp({ article: 'roles' })`.
- First run: `setHowMuch('', 'calm' | 'normal' | 'complete')` from `@/sdk/help.ts`.
- Something removed or changed: a line in `data/news.json` with the version, `kind`, the module and `instead`.
