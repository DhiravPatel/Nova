# Scheduled tasks (AUT-01, 02, 03, 07, 08)

App `automation` (`web/src/apps/automation`). `openApp('automation', { edit: 'new', snippet, project })` begins a schedule for a snippet.

## State
| Feature | State | Missing |
|---|---|---|
| AUT-01 Schedule a task | partly | commands, snippets and requests; "task" of a project waits for RUN; a machine identity for a schedule is not offered |
| AUT-02 Take over existing jobs | complete | – |
| AUT-03 Look at runs | complete | – |
| AUT-07 Limit time and repetition | complete | – |
| AUT-08 Run now or as a trial | complete | – |

Jobs that somebody adopted under Getting started carry a mark with their project (`found`, `project`, `projectName` in `automation.tables`); nobody sees a mark for a project they may not see. Lines of the own table have no account in their key, so the same line of another person would be marked too.

## Work of NOVA itself
A module offers work under `aut.own.<name>` (`Own` in `internal/modules/aut/own.go`: `May`, `Do`) and stores a schedule with `Keep`. Such a schedule has the kind `nova`, needs no shell and no worker, runs with the rights of its owner, and asks them again before each run. It can be paused, run and removed here, and is made and changed only in its own app. The first one is the clean-up of containers (CTR-24).

## Actions
| Action | Right | Risk |
|---|---|---|
| `automation.list`, `.get`, `.runs`, `.runs.get` | `automation.read` | reads |
| `automation.sources`, `.preview`, `.tables` | `automation.manage` | reads |
| `automation.save`, `.pause`, `.remove`, `.restore`, `.adopt`, `.give-back`, `.try` | `automation.manage` | change |
| `automation.run`, `.stop` | `automation.run` | disrupt |

Streams: `automation.watch` (list), `automation.log` (one run), `automation.try.log` (trial).
Events: `schedule.changed`, `run.finished`.
Settings: `aut.time-limit-of-a-run`, `aut.keep-runs`, `aut.runs-at-the-same-time`, `aut.make-up-for-missed-runs`.

## Records of Core
`aut_schedules`, `aut_runs`, `aut_known` (jobs of the system that were seen).

## Operations
Worker, as the account of the person: `aut.start`, `.keep`, `.state`, `.log`, `.tail`, `.wait`, `.stop`, `.look`. A run has its own keeper process, so it survives a restart of NOVA. Lines of the person's own table go through `aut.tables`, `aut.take`, `aut.give`.
