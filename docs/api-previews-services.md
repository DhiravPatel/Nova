# Previews, ports and services: actions and interfaces

Times are RFC 3339. Permissions and risks are those of the catalogue. Reasons: `decisions/preview-origin.md`,
`decisions/services-and-safety-timer.md`.

## Ports and previews (`internal/modules/prv`)

| Action | Input → answer |
|---|---|
| `ports.list`, `ports.watch` (stream) | `{show: own\|all, sort: reach\|port\|program}` → `{seq, ports: Port[], others, gate, version}` |
| `previews.open` | `{port, path?, where?: window\|tab, name?: local\|outside, replace?}` → Open |
| `previews.list` | → `Open[]`, only those a browser has fetched |
| `previews.close` | `{id}` |
| `previews.separation` | → `{kind: "local-ports", ports[], on, off?: {reason: person\|border, at, by, ways?}, proven, last?: Border}` |
| `previews.separation.set` | `{kind, on}`; Owner, Critical, confirmation `previews` |
| `previews.border.start` | → `{id, canary, origin, address}` |
| `previews.border.report` | `{id, results: [{way, crossed, detail?}]}` → Border; all nine ways are required |
| `previews.border.touch` | only the test page calls it, and it must never succeed |
| `ports.holder` | `{port, project?}` → `{port, state: free\|waiting\|held, holder?: Port, can?: stop\|system\|foreign\|nova\|unknown, owner?, supervisor?, earlier, suggest, setter, notice?}`; `suggest` is a free port |
| `ports.release` | `{port, id, start, name, force?}` → `{state, port, again, supervisor?}` |
| `ports.move` | `{project, from, to}`; needs `SetPort` of the projects |

- Open: `{id, address?, origin, port, path, where, name, kind, silent, at}`. `address` works once, for 30 seconds.
- Port: `{port, addresses[], only6, own, account?, hidden, id?, start?, started?, program?, line?, certain, maybe?[], unit, kind, forwards?, reach, around, new, project?, closed?}`.
  `certain: false` means the program is one of `maybe`. `hidden`: another person's program whose name this person may not see.
- Ways: `cookie storage answer wish live parent leave channel worker`.
- Codes: `PRV-BORDER-UNTESTED` (run the test, then open again), `PRV-ONE-AT-A-TIME` (`port`, `id`; ask, then `replace: true`), `PRV-NAME`, `PRV-OFF`,
  `PRV-NOVA`, `PRV-ENGINE`, `PRV-OUTER`, `PRV-CLOSED`, `PRV-TOO-MANY`, `PRV-TEST-OVER`, `PRV-TEST-INCOMPLETE`, `PRV-HOLDER-CHANGED`, `PRV-NO-PROJECT`.
- Event: `preview.opened {port, where}`.

To open a preview from another app, go to the app Previews; it runs the border test and asks before it replaces another one.

Used if provided: `"prj.ports"` with `PortOf(port) (project, name string, ok bool)`, `MaySee(person *core.Person, project string) bool` and
`SetPort(c *core.Ctx, project string, from, to int) error`.

## Services (`internal/modules/svc`)

| Action | Input → answer |
|---|---|
| `services.list`, `services.watch` (stream, with `seq`) | `{group?: mine\|applications\|system\|failed\|personal\|all, sort?: state\|name\|memory}` → `{services: Service[], counts, changes: Change[], now, minutes, personal?}` |
| `services.get` | `{unit}` → Service and `{file, account, aliases, needs, neededBy, conflicts, ports, effects}` |
| `services.start`, `services.reload` | `{unit, also?[]}` → job, result `{unit, state, wakes[], tested, reset}` |
| `services.stop`, `services.restart` | the same; Disrupt, confirmation = name without `.service` |
| `services.restart-vital` | `{unit, action?: restart\|reload, minutes?: 1–10}` → Change; Critical |
| `services.confirm`, `services.take-back` | `{id}` → Change |
| `services.protect` | `{unit, on}`; Critical |

- Service: `{unit, name, title, known, group, state, since, memory, project, vital, can[], triggers: [{name, armed}], restarts, exit: {code, signal, at, text, cause}, atStart}`.
  `state`: `off starting running failed stopping waits done masked`.
- `effects.{stop,restart,reload}`: `{others, class, by}`: what else is affected and why it is protected.
- `also` names the triggers (sockets, timers) that are stopped with the service, so that it is not woken again.
- Change: `{id, unit, action, began, until, left, state: waiting|confirmed|returned|broken, reason: timer|start|person|failed, proof, settled, restored[], trouble[]}`.
- Codes: `SVC-MACHINE`, `SVC-GONE`, `SVC-NOT-USABLE`, `SVC-NOT-STOPPED`, `SVC-MINIMUM`, `SVC-TOO-MANY`, `SVC-NOT-VITAL`, `SVC-NOT-RUNNING`, `SVC-NO-RELOAD`, `SVC-VITAL-FAILED`, `SVC-VITAL-BROKEN`, `SAFETY-BUSY`, `SAFETY-NO-PROOF`, `SAFETY-NOT-YET`, `SAFETY-OVER`.
- Settings: `svc.time-to-confirm-vital-changes`, `svc.personal-services`.
- Without a browser: `sudo nova confirm`, `sudo nova confirm --undo`.

Events:

| Event | Data |
|---|---|
| `service.state-changed` | `{from, to, reason: asked\|itself, by, action, exitCode}`; `asked` is no failure |
| `service.failed` | `{exitCode, signal, cause, restarts, by?}` |
| `protection.reverted` | `{change, reason, state, began}`, once for each change |

Provided: `"svc"`, `"svc.labels"` (`Label(procs.Unit)`), and the alert source `service-failed`.
Other modules that make dangerous changes use `internal/helper/safety`.
