# Snippets (RBK-01, RBK-02)

App `snippets` (`web/src/apps/snippets`). `openApp('snippets', …)` understands `{ snippet, shell }` (fill in and run, in this shell if wanted), `{ edit: 'new' }` and `{ command }` (a new snippet from a command; it leaves the address at once).

## State
| Feature | State | Missing |
|---|---|---|
| RBK-01 Save a command | complete | – |
| RBK-02 Fill in and run | complete | running on several servers waits for FLT |

## Actions
| Action | Right | Risk |
|---|---|---|
| `snippets.list`, `.get`, `.fill`, `.runs` | `runbooks.run` | reads |
| `snippets.suggest`, `.versions` | `runbooks.write` | reads |
| `snippets.save`, `.remove`, `.return`, `.restore` | `runbooks.write` | change |
| `snippets.release` | `people.manage` | change |
| `snippets.run` | `runbooks.run`, and `terminal.use` unless the snippet was released | change |

Stream: `snippets.watch`. Event: `snippet.run`. Offered to others: `rbk.start` (start line of a profile), `aut.source.snippet` (schedules).

`snippets.fill` returns the finished line and its mark; `snippets.run` refuses every other line (`RBK-LOOK`). Values are quoted by `internal/modules/rbk/form`, never pasted in. Snippets that delete or are critical, and every change on a production server, are asked about once more in the page.

## Records of Core
`rbk_snippets`, `rbk_versions`, `rbk_secrets` (only which secret of SCR belongs to which blank), `rbk_last` (last values without secrets), `rbk_runs`.

## Operations
Worker: `term.type` and `term.open` for terminals, and in the background a run like that of a schedule (`aut.start`, without a schedule). Secrets go to the program on its environment, never in the line or in an argument.
