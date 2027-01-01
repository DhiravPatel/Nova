# Priorities, explanations, project use, cloud limits, checks and changes (MON-04 to 09, 13, 14)

The basis (health, history, programs) is described in `docs/api-monitor-alerts.md`. Why checks run in the sender: `docs/decisions/checks.md`. No new helper operation: ending a program and its priority use `mon`'s existing one.

## Actions
| Action | Feature | Right | Input | Note |
|---|---|---|---|---|
| `mon.program.end`, `.priority` | MON-04 | `processes.control` | as before | the answer names the unit, and `MON-04-E1/E2` if it starts again or waits for a disk |
| `mon.memory` | MON-05 | `metrics.read` | period | shares that add up, who uses it, pressure, emergency stops |
| `mon.disk`, `mon.network` | MON-06, 07 | `metrics.read` | period | waiting time, units and programs; unusual traffic |
| `mon.use` | MON-08 | `metrics.read` | `period`, `shared` | each project, shared parts, the system and NOVA itself |
| `mon.use.assign` | MON-08 | `projects.edit` | `unit`, `projects[]` | empty list: back to the automatic choice |
| `mon.cloud`, `mon.cloud.warn` | MON-09 | `metrics.read`, `alerts.manage` | – | says "estimated" unless a provider gives the numbers |
| `mon.checks`, `mon.check.get` | MON-13 | `metrics.checks` | `id`, `days` ≤ 90 | availability is cut, never rounded up |
| `mon.check.save`, `.try`, `.run`, `.pause`, `.remove`, `.restore` | MON-13 | `metrics.checks` | see `Check` in `checks.go` | `inner` needs `server.settings`; 20 trials a minute |
| `mon.changes` | MON-14 | each entry by its own right | `around`, `hours` ≤ 168, `show[]`, `project` | says how many entries are hidden or small |

Operation of the sender: `check.ask` (`kind` web, port, name or certificate; `target`, `port`, `expect`, `inner`).

## Records
`mon_check` and `mon_assign` belong to the records and to their copies. `mon_check_hour`, `mon_check_fail`, `mon_use`, `mon_mark`, `mon_state` are in the store that may be lost. Results of checks are kept for 400 days, one line an hour.

Events: `check.failed`, `cloud.throttled`, `memory.emergency-stop`, and as before `health.changed`, `process.ended`.

## Between modules
| Name | Form | Direction |
|---|---|---|
| `cld.machine` | `mon.CloudLink` | used: kind of machine, credit and prices from a provider |
| `changes.<name>` | `mon.Lines` | used: a module puts its own lines on the time line; alerts do |
| `mon` → `ChangesAround`, `UnusualTraffic` | methods | offered to ALR and SEC |
| events of the catalogue | `marks.go` | each has a right, a kind and a sentence. Package and service changes appear once PKG and SVC send them |

## Price (chapter 8.1), measured in the VM
Collector 0.053 % of a core; Core with the collector 6.1 MB resident. 100 checks a minute apart: 0.6 % of a core together with the sender. The sender stays awake while checks exist. A second run on an overloaded computer (a plain loop took about four times as long there) showed 0.29 % and 2.1 %, above the limit of the test; to be measured again on a quiet machine: `NOVA_PRICE=1`, `TestMON_R1_CollectorInCore` and `TestMON13_T07_PriceOfAHundredChecks`.

## Not offered
Space on disk for each project, prices without a provider, checks from another place, the number of open connections before a program is ended.
