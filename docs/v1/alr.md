# Own rules, remedies, answers, quiet times, floods and the sign of life (ALR-02, 04, 05, 06, 08, 09)

The basis (standard rules, channels) is described in `docs/api-monitor-alerts.md`. No helper operation of its own: a remedy is an action of another module, and the kernel judges it as at any other place.

## Actions
| Action | Feature | Right | Note |
|---|---|---|---|
| `alerts.choices`, `alerts.own.preview` | ALR-02 | `alerts.manage` | curves and events that this person may see; 30 days of the past |
| `alerts.own.save {…, anyway}` | ALR-02 | `alerts.manage` | `ALR-02-E1` with `better` if it would speak too often; a foreign curve looks like a missing one |
| `alerts.own.versions`, `.restore {id, version}`, `.remove`, `.test` | ALR-02 | `alerts.manage` | version 0 is the last one |
| `alerts.get {id, view}` | ALR-04 | `alerts.read` | `steps`, `books`, `changes`, `curve`, `above`, `below`; `view: short` for phones |
| `alerts.step {id, step}` | ALR-04 | `alerts.respond` | writes down that a step was tried; `ALR-04-E1` if the cause stays |
| `alerts.take`, `.join`, `.give-back`, `.postpone`, `.note`, `.close` | ALR-05 | `alerts.respond` | `ALR-05-E1` if somebody was faster; closing with the cause still there needs a reason |
| `alerts.windows`, `alerts.window.set`, `.extend`, `.end` | ALR-06 | `alerts.read`, `alerts.manage` | always with an end (`ALR-06-E1`); repeated at most for a year |
| `alerts.floods.set {by, repeat, minutes}`, `alerts.report` | ALR-08 | `alerts.manage` | `by` cause, project, time or off |
| `alerts.life`, `.life.set`, `.try`, `.confirm`, `.off` | ALR-09 | `alerts.manage` | the address has to be https and outside; the first sign is sent at once |

Settings: `alr.sign-of-life` (minutes, 0 is off), `alr.repeat-critical-alerts`, and the older ones.

## Records
`alr_own` (every form of a rule), `alr_window`, `alr_meta` (`life`, sealed address; combining), more columns in `alr_alert`. Events: `alert.acknowledged`, `alert.rule-changed`, `alert.window-started`, `heartbeat.missing`.

## Between modules
| Name | Form | Direction |
|---|---|---|
| `alerts` → `Pause(ctx, Work)`, `Resume(ctx, key)` | methods | offered: quiet while a module works on certain objects. Releases and restarts use it by their events |
| `alerts` → `AddSource` | method | offered: a module is the source of a rule |
| `alerts.runbooks` | `func(*core.Ctx, string, core.Object) []alr.Book` | used if AUT offers it |
| `prj.where`, `mon`, `search`, `desk` | – | used |

A remedy names an app with its parameters, or an action with its input. `TestALR04_EveryStepExists` (`internal/modules/steps_test.go`) compares all of them with the real actions, their fields and the tabs in the web sources.

## Limits
- NOVA cannot notice its own death; the other place of ALR-09 has to. Tested with a local stand-in only.
- No condition on log lines (needs LOG), no teams and no escalation to the next person.
