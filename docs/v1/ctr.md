# Containers: engine, creating, shell, limits, changing, removing, checks
Scope: CTR-02, 05, 08, 09, 10, 11, 25. Images, volumes, networks and stacks: `ctr-images.md`.

## Actions
Rights come from `internal/core/rights.go` and the catalogue. `ref` is `engine`, `id`, `name`. "Job" answers with a job that is followed with `jobs.get`.

| Action | Input | Answer |
|---|---|---|
| `containers.engine.look` | `avoid` (address ranges) | system, `choices`, `older` packages, memory, disk, `range`, `firewall`, `made`, `advice`, `containers` that would stop |
| `containers.engine.install` | `kind`, `avoid`, `replace` (repeats the older packages) | job: version, range, packages, `untested` |
| `containers.engine.remove` | `kind` | job: packages, data that stay. Only for an engine that NOVA installed |
| `containers.describe` | `engine`, `image`, `project` | ports, folders, variables, user and processor of the image; `present` |
| `containers.judge` | `engine`, `plan`, `project`, `id` | the guard's verdict, lost data, free name, differences, Compose text. Changes nothing |
| `containers.create` | `engine`, `plan`, `project`, `env`, `reason`, `lose`, `unlimited` | job: `ref`, state |
| `containers.plan` | `ref` | the present settings as a plan, `sharing`, `stack`, `tool`, `pending`, `keepFor` |
| `containers.change` | `ref`, `plan`, `env`, `reason`, `ifFails` (`back`, `leave`), `lose` | job: the new `ref`, `until` |
| `containers.change.back` | `ref` | job: the earlier container runs again |
| `containers.kept` | `container` | ways back, with differences |
| `containers.needs` | `ref` | use, limits, seven days of values, suggestion, kills, limits before |
| `containers.limits` | `ref`, `memory`, `cpus` | before and after |
| `containers.limits.back` | `ref` | before and after |
| `containers.health` | `ref` | check, rule, restarts, `forced` |
| `containers.health.set` | `ref`, `check`, `rule` (`do`: `tell`, `restart`, `limited`; `times`, `minutes`), `now`, `lose` | the rule, and a job if the check counts now |
| `containers.holds` | `ref` | files inside, volumes with size and users, addresses, neighbours |
| `containers.remove` | `targets` (1 to 100), `volumes` (by name), `stop`, `lose` | job: what went and what stayed of each |
| `containers.removed` | – | settings of removed containers, 30 days |
| `containers.shell.open` | `ref`, `user` (`own`, `root`), `helper`, `reason` | `door`, valid once, for one minute and one session |

Streams: `containers.health.try` (ten runs and a summary), `containers.shell` (the messages of the terminal, with the door as `id`), `containers.save` (download: what was written inside, as an archive; needs `containers.exec`).

## The plan
A plan has named fields only (`internal/broker/api/make.go`). There is no raw body for the engine. Values of secrets come from Secrets (`from`) or stay as they are (`keep`); the form never receives them.

Errors that ask something: `CTR-GUARD-ASKS` (reason), `CTR-05-E2` and `CTR-10-E2` (data would be lost), `CTR-05-E3` (name taken, with a free one), `CTR-NO-LIMIT`, `CTR-RUNS`, `CTR-SHELL-REASON`, `CTR-09-E1` (limit below the present use).

## Records
| Table | Holds | Life |
|---|---|---|
| `ctr_own` | the project that was chosen at creation | with the container |
| `ctr_kept` | changes with the kept container | `ctr.keep-replaced-containers` |
| `ctr_removed` | settings of removed containers without covered values | 30 days |
| `ctr_rule` | rule after a failed check, and a check that waits | with the container's name |
| `ctr_limit` | limits before the last change | until undone or changed |
| `ctr_need` (volatile) | use, one value in ten minutes | 7 days |

Settings: `ctr.keep-replaced-containers` (24 h, 0 to 168), `ctr.log-size-for-each-container` (10 MB, in 3 files).

Events: `engine.installed`, `container.created`, `container.recreated`, `container.removed`, `container.limits-changed`, `container.unhealthy`, `container.shell-opened`.

## Operations of the privileged helper
| Operation | Does |
|---|---|
| `pkg.engine.look` | reads system, packages, routes, memory, disk, firewall |
| `pkg.engine.install` | source with an embedded key, a fixed list of packages, settings, start, test container |
| `pkg.engine.remove` | stops containers, removes exactly the packages it noted, puts settings back. Data stay |

Inputs are the kind of engine, private address ranges, and a repetition of the older packages that were shown.

## Operations of the Engine Broker
`containers.plan`, `.make`, `.replace`, `.swap`, `.limits`, `.holds`, `.remove`, `.try`, `.shell`, `.save`, `.fetch`, `.describe`. Each create and change passes the guard inside the broker, also when Core has asked before.

## Limits
- Without root (CTR-02) is not offered.
- NOVA does not install engines on systems it does not support itself.
- A limit cannot be taken away while a container runs; that needs "Change settings".
- A MAC address that was set by hand is not carried over.
- A shell ends with its window.
- Backups do not include volumes of containers by themselves. The page says so before a volume is deleted.
- There is no alert at 90 % of a limit, because the rules of ALR have none for single containers.
