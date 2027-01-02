# Environments, end of support, unused versions and weaknesses (RUN-04, 05, 06, 08)

The pages are in the app Projects: *Languages* (`{runtimes: true}`) and the tab *Languages and packages* of a project. Reasons for the decisions: `docs/decisions/runtimes.md`.

## State
| Feature | State | Missing |
|---|---|---|
| RUN-04 Python environments | complete | – |
| RUN-05 End of support | complete | the transition in a container is only suggested in words |
| RUN-06 Unused versions | complete | STO does not list them in its clean-up yet |
| RUN-08 Weaknesses | complete | upgrades on a branch for npm and pip only |

## What ships with NOVA, and what needs the internet
| Data | Ships with NOVA | How old | New data |
|---|---|---|---|
| Calendar of Node.js and Python | yes, `internal/worker/run/cal/calendar.json`, with the usual changes for each line | the day is on the page; a warning after 60 days (`RUN-05-E1`) | only when somebody presses *Update calendar* (github.com/nodejs/Release and peps.python.org) or brings in a file |
| Known weaknesses | **no** | the day is on the page; a warning after a week (`RUN-08-E1`) | osv.dev and the list of attacks of CISA, for the first time when somebody presses *Check now*, then once a day for this project |

Core has no network. The Session Worker of the account that the project belongs to loads both.

## Actions
| Action | Permission | Input → answer |
|---|---|---|
| `projects.environment.make` | `projects.run` | `{project, place?: inside\|central}` → job; needs trust |
| `projects.environment.remove` | `projects.run` | `{project}` → `{freed}` |
| `runtimes.support` | `runtimes.read` | → `{checked, origin, languages[], days, warning?, lines[]}`; names only projects that the person may see |
| `projects.support` | `projects.read` | `{project}` → the same for one project, without services and the next version |
| `runtimes.calendar.update`, `.import {text}` | `server.settings` | → `{checked}` |
| `runtimes.calendar.date` | `server.settings` | `{lang, line, day, reason}`; an empty day brings back the official one |
| `projects.support.later` | `projects.edit` | `{project, lang, line, until, reason}`; an empty day warns again |
| `projects.support.warn` | `projects.edit` | `{project, days}`, 30 to 365, 0 as on the server |
| `projects.runtimes.trial` | `projects.run` | `{project, lang, version}` → job → `{version, stage, detail?, check, before?}`; needs trust |
| `runtimes.unused` | `runtimes.read` | → `{items[], trash[], free}` |
| `runtimes.unused.remove` | `runtimes.install` | `{items[{kind, id}]}` → `{items[], size, freed}`; `RUN-06-E1` names the user, and then nothing is moved |
| `runtimes.trash.return`, `.empty` | `runtimes.install` | `{id}`; `.empty` without an id takes everything |
| `projects.weaknesses` | `projects.read` | `{project}` → the last result with decisions; asks nobody |
| `projects.weaknesses.check` | `projects.read` | `{project}` → job |
| `projects.weaknesses.keep`, `.return` | `projects.edit` | `{project, weakness, package, kind: aside\|watch, reason, until}` |
| `projects.weaknesses.level` | `projects.edit` | `{project, level, dev: apart\|yes\|no}` |
| `projects.weaknesses.branch` | `projects.edit` and `git.use` | `{project, weakness, package, version, file}` → job → `{branch, commit, changes[], parents[]}`; npm and pip; needs trust |

Events: `runtime.support-ending` (once for each project and stage: in time, 30 days, over), `runtime.removed`, `runtime.installed`, `project.weakness-found` (once for each weakness until it is gone), `project.runtime-changed`.

## Between modules
| Name | Form | Direction |
|---|---|---|
| `run` | `*run.Module` with `Check(j, p)` and `Relock(j, p)` | offered to GIT |
| `run.weaknesses` | `run.Weaknesses` | offered to SEC and DEP: the last result without asking, or a new comparison |
| `run.support` | `run.Supports` | offered to SEC, PRJ and ALR |
| `git` | `BranchWith` | used for the branch with an upgrade |
| `dom.names` | `NamesOf(project, part)` | used: a project with a domain counts as reachable |

## Environments (RUN-04)
`.venv` in the project, or a central folder with a link `.venv` in the project. NOVA writes a `.gitignore` *inside* the environment (central: a line in `.git/info/exclude`), so no file of the project changes. Its programs come first in terminals, parts and hooks. An environment with another name that the person made is used and never changed. One that points to a removed Python or came from another computer is named and made anew in one click; a start of a trusted project does it by itself.

## Weaknesses (RUN-08)
- Lock files of npm, pnpm, yarn, bun, pip (`requirements.txt` with exact versions), poetry, uv and pipenv are read; nothing of the project is run.
- Sent are names and versions of packages that come from the public registries according to the lock file and `.npmrc`. **Limit:** a private package that lies on registry.npmjs.org itself cannot be told from a public one, so its name is sent.
- Order: the package is itself an attack or is used for attacks (CISA), then severity together with a domain that leads to the project, then the rest. Tools for development stand apart.
- For a package that came along, the page names the direct one that brings it. The version shown is the smallest one without any known weakness.
- An entry put aside needs a reason and an end within a year. A watched entry tells when a correction exists.

## Trial of a version (RUN-05)
The project is copied without `node_modules`, environments, `.git` and files with secrets (`.env*`), its packages are installed there with the other version, and its own check runs (script `check` or `test`, `pytest`). If it fails, the same copy is tried with the present version, because a check that fails with both says nothing about the version. Limits: 100,000 files, 2 GiB.

## Signed calendar
`go run ./tools/release sign -kind calendar` signs a calendar with the key of the notices. People bring the file in on the page; NOVA does not fetch it by itself.
