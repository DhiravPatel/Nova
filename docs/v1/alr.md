# Own rules, remedies, answers, quiet times, floods and the sign of life (ALR-02, 04, 05, 06, 08, 09)

The basis (standard rules, channels) is described in `docs/api-monitor-alerts.md`. No helper operation of its own: a remedy is an action of another module, and the kernel judges it as at any other place.

## State
| Feature | State | Missing |
|---|---|---|
| ALR-02 Own rules | partly | teams as recipients (COL) |
| ALR-04 Alert with its remedy | complete | runbooks appear once somebody offers `alerts.runbooks` |
| ALR-05 Acknowledge, postpone, close | complete | no escalation to a next person |
| ALR-06 Quiet times | complete | |
| ALR-08 Prevent floods | complete | |
| ALR-09 Sign of life | complete | only tried with a local stand-in; a second NOVA as the other place needs FLT |
| CTR-09 Container near its limit | complete | rule `container-near-its-limit`, not in chapter 7.5 |

On an installed package: `web/e2e-real/alerts.spec.ts` passes. Real channels: not tested.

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

## The rule for single containers
`container-near-its-limit`: 95, 90 or 80 percent of the memory limit for 10, 5 or 2 minutes (calm, normal, strict); it ends 5 points below. The value can be changed like every other. Containers without a limit never fire. It is shown only if the server has control groups and CTR is there. While nobody can read the groups, alerts neither begin nor end.

## Rules on a search in the logs
A condition of the kind `log` holds `search` (`sources`, `text`, `levels`) and fires when at least so many entries fit within the window. At most 20 such rules; each is looked at every 30 seconds and goes on where it ended. Whoever makes it needs `logs.read` for every source. A message names the rule and the number, never a line of the log. While the logs cannot be read, the alert neither begins nor ends.

## Nothing lost, nothing twice
- What the channels have not learned yet stands in the alert itself (`untold`) from the moment it opens. The deliveries and the removal of this note are one step in the database.
- Attempts reach over more than a day (ten in all). The alert about the channel itself comes after the third.
- After an outage waiting messages are joined. Below critical never more than the limit of an hour goes out, also for messages that cannot be joined. Critical ones are joined in groups of 20, so that each of them is named. PagerDuty gets every alert by itself.
- A quiet time of the packages (`Pause` with the key `packages`) covers the named services and projects, is taken over after a restart of Core, ends with the job or after an hour, and then reports what is still broken.
- When somebody leaves, their personal quiet times end; their channels stay and those who manage channels are asked whose they are.

## The sender
Besides the check of addresses: at most three redirections, which learn neither the first address (`Referer`) nor the keys; 64 KB of headers, 2 KB of an answer, 1 MB in a conversation with a mail server, 25 seconds for everything. The words of the other side are stored and shown, so address, path, keys and password are taken out of them first. If the own addresses cannot be read, nothing is sent.

## Limits
- NOVA cannot notice its own death; the other place of ALR-09 has to. Tested with a local stand-in only.
- No teams and no escalation to the next person.
