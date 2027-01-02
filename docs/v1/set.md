# History, modules, region and back to standard (SET-05, 06, 07, 10)

The basis (values, search, confirmation) is described in `docs/api-settings-audit-backup.md`. Reasons: `docs/decisions/desktop.md`. No helper operation.

## State
| Feature | State | Missing |
|---|---|---|
| SET-05 Look at and reverse changes | complete | settings hold no secrets, so "its old version is used" (T04) has no case; the time line of the monitor does not show them |
| SET-06 Switch modules on and off | complete | the Monitor does not show the saving (T11); the page itself shows memory and use |
| SET-07 Language and region | partly | only English exists: no choice of a language, E1, writing from right to left; no first day of the week, because no calendar uses it |
| SET-10 Back to standard | partly | no policies (E1 says instead which values stay because the person may not change them) and no file as the standard (T04): SET-04, SET-09 and INS-17 come later |

## Actions
| Action | Right | Input | Note |
|---|---|---|---|
| `settings.back.look` | signed in; area `server`: `server.settings` | `area` own or server, `to` before, start or copy, `scope` one, group, since or all, `key`, `group`, `id`, `since`, `copy`, `connection` | the plan: `items`, `left` (`gone`, `right`, `connection`), `light`, `mark` |
| `settings.back.own` | signed in | the same and `mark`, `reason` | own settings only |
| `settings.back.server` | `server.settings` | the same | refuses important ones with `SET-IMPORTANT` |
| `settings.back.important` | `server.settings`, name and identity | the same | object "settings of this server" |
| `settings.copies` | like `look` | `area` | the last ten copies |
| `settings.modules.get`, `.set` | `server.modules` | `states {CODE: on, view or off}`, `reason` | `.set` answers with the states before |
| `settings.region.get` | signed in | – | forms of this person and the zone of the server |

Faults: an unfitting old value is replaced by the nearest one in the plan; `SET-06-E1` with `missing [{module, needs}]`; `SET-NEEDED`; `SET-PLAN-CHANGED`; `SET-NOTHING`. Every action of a module that is off answers `MODULE-OFF`, one that only shows things `MODULE-VIEW`.

Settings: `set.region`, `set.time-zone`, `set.clock`, `set.dates`, `set.numbers` (personal), `set.time-zone-of-the-server`.

## Records
`set_copy` (ten for each area), `settings_history.batch` for changes that were made together. The states of modules are a fact of the module. Event: `module.switched` with `module` and `state`.

## For other modules
- `k.Pause(code, off)` (core) ends the background work of one module (`k.Every`, `k.Go`) and starts it again. It is used for modules with `stops` in `switch.go`.
- `format`, `momentOf`, `dayOf`, `zoneNow` in `@/sdk` follow the person's zone and forms. Use them in place of `Intl` or `getHours()`.
