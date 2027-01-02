# Priorities, explanations, project use, cloud limits, checks and changes (MON-04 to 09, 13, 14)

The basis (health, history, programs) is described in `docs/api-monitor-alerts.md`. Why checks run in the sender: `docs/decisions/checks.md`. No new helper operation: ending a program and its priority use `mon`'s existing one.

## State
| Feature | State | Missing |
|---|---|---|
| MON-04 End or slow down a program | partly | open connections are only known for programs of the own account; for others a helper action would be needed |
| MON-05 Explain memory | complete | |
| MON-06 Disk speed | complete | limits of the provider only if CLD offers `cld.machine` |
| MON-07 Network | complete | prices only from CLD |
| MON-08 Use of each project | complete | volumes and databases are not in the number for space; Containers and Databases show them |
| MON-09 Limits of the cloud | complete | without CLD everything is an estimate and says so |
| MON-13 Checks | partly | another place to ask from (FLT); "here" only |
| MON-14 What changed | complete | |

People with a role on single projects cannot open the pages, because `metrics.read` counts for the whole server (open decision, `docs/INTEGRATION.md`). On an installed package: `web/e2e-real/monitor.spec.ts` passes.

## Actions
| Action | Feature | Right | Input | Note |
|---|---|---|---|---|
| `mon.program.end`, `.priority` | MON-04 | `processes.control` | as before | the answer names the unit, and `MON-04-E1/E2` if it starts again or waits for a disk |
| `mon.memory` | MON-05 | `metrics.read` | period | shares that add up, who uses it, pressure, emergency stops |
| `mon.disk`, `mon.network` | MON-06, 07 | `metrics.read` | period | waiting time, units and programs; unusual traffic |
| `mon.use` | MON-08 | `metrics.read` | `period`, `shared` | each project, shared parts, the system and NOVA itself |
| `mon.use.assign` | MON-08 | `projects.edit` | `unit`, `projects[]` | empty list: back to the automatic choice |
| `mon.space.count` | MON-08 | `metrics.read` | – | job: counts the folders of the projects now; `MON-COUNTING` if it already runs |
| `mon.cloud`, `mon.cloud.warn` | MON-09 | `metrics.read`, `alerts.manage` | – | says "estimated" unless a provider gives the numbers |
| `mon.checks`, `mon.check.get` | MON-13 | `metrics.checks` | `id`, `days` ≤ 90 | availability is cut, never rounded up |
| `mon.check.save`, `.try`, `.run`, `.pause`, `.remove`, `.restore` | MON-13 | `metrics.checks` | see `Check` in `checks.go` | `inner` needs `server.settings`; 20 trials a minute |
| `mon.changes` | MON-14 | each entry by its own right | `around`, `hours` ≤ 168, `show[]`, `project` | says how many entries are hidden or small |

Operation of the sender: `check.ask` (`kind` web, port, name or certificate; `target`, `port`, `expect`, `inner`).

## Records
`mon_check` and `mon_assign` belong to the records and to their copies. `mon_check_hour`, `mon_check_fail`, `mon_use`, `mon_mark`, `mon_state`, `mon_space` are in the store that may be lost. Results of checks are kept for 400 days, one line an hour.

Events: `check.failed`, `cloud.throttled`, `memory.emergency-stop`, and as before `health.changed`, `process.ended`.

## Between modules
| Name | Form | Direction |
|---|---|---|
| `cld.machine` | `mon.CloudLink` | used: kind of machine, credit and prices from a provider |
| `changes.<name>` | `mon.Lines` | used: a module puts its own lines on the time line; alerts do |
| `mon` → `ChangesAround`, `UnusualTraffic` | methods | offered to ALR and SEC |
| `mon` → `Limited(from)` | method | offered to ALR: containers that use at least this share of their memory limit. Read from `memory.max` and `memory.current` without the file store; names and projects from `ctr.labels` |
| `mon` → `Undecided()` | method | offered to ALR: rules about which nothing is known yet after a start, so that no alert ends by mistake |
| events of the catalogue | `marks.go` | each has a right, a kind and a sentence. Package and service changes appear once PKG and SVC send them |

## Space of projects
Once a day, and by button, the folder of each project is counted with the account of this project (`sto.map` of the worker). What this account may not read is not counted, and the page says so. A project inside another one is part of both numbers.

## Price (chapter 8.1), measured in the VM
Collector 0.053 % of a core; Core with the collector 6.1 MB resident. 100 checks a minute apart: 0.6 % of a core together with the sender. The sender stays awake while checks exist. A second run on an overloaded computer (a plain loop took about four times as long there) showed 0.29 % and 2.1 %, above the limit of the test; to be measured again on a quiet machine: `NOVA_PRICE=1`, `TestMON_R1_CollectorInCore` and `TestMON13_T07_PriceOfAHundredChecks`.

The address of a check can carry a key after the question mark. Its default name and `check.failed` leave that part out.

## Not offered
Prices without a provider, checks from another place, the open connections of programs of other accounts.
