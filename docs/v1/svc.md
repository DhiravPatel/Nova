# Services (SVC-03, 04, 05, 06, 07, 09, 13)

App `services` (`web/src/apps/services`). `openApp('services', …)` understands `{ unit }`, `{ group: 'timers' }`, `{ create: true, command, dir, project }` and `{ power: true }`.

## State
| Feature | State | Missing |
|---|---|---|
| SVC-03 Start with the server | complete | – |
| SVC-04 Understand a service | complete | the drawing of dependencies is a list |
| SVC-05 Turn a program into a service | complete | – |
| SVC-06 Change settings | complete | the text has no completion while typing |
| SVC-07 Solve failed services | partly | the assistant (AIA) is not offered |
| SVC-09 Timers | complete | – |
| SVC-13 Restart or switch off | partly | approval by a second person follows the general policy; the way to the console of the provider is shown only if it was stored |

## Actions
| Action | Right | Risk |
|---|---|---|
| `services.list`, `.get`, `.explain`, `.settings`, `.failures`, `.timers`, `.timers.preview` | `services.read` | reads |
| `services.start-mode` | `services.control` | change |
| `services.settings.set`, `.load` | `services.edit` | disrupt / change |
| `services.try`, `.create`, `.create-as` (own or system account), `.remove` | `services.create` | change, critical for an account with more rights, disrupt for `.remove` |
| `services.mark-seen` | `services.control` | change |
| `services.timers.set`, `.pause` | `services.control` | change |
| `server.power.look` / `.set` / `.cancel` | `server.power` | reads / critical / change |

Events: `service.state-changed`, `service.failed`, `protection.reverted`, `server.restarting`, `server.started`.
The desktop of everybody who is signed in shows `server.restarting` with the person, the reason and the seconds that are left.
Settings: `svc.time-to-confirm-vital-changes`, `svc.personal-services`, `svc.restarts-allowed`.

## Records of Core
`svc_entry` (services made with NOVA), `svc_past` (restarts with reasons), `svc_seen` (failures that do not matter), `svc_power` (the one plan for a restart), `svc_told`.

## Operations of the privileged helper (`internal/helper/svc`)
`svc.enable`, `svc.create`, `svc.remove`, `svc.addition` (reads), `svc.write`, `svc.load`, `svc.clock`, `svc.power`, and from before `svc.control`, `svc.protected`, `svc.protect`, `svc.restart-vital`, `safety.*`. Every operation has fixed fields; names, paths and settings are checked there again. Files of the system are never changed, only additions beside them.

Trying a program (`svc.try`) is no operation of the helper: the worker does it as the account of the person.
