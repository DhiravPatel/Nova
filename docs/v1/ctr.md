# Containers: engine, creating, shell, limits, changing, removing, checks
Scope: CTR-02, 05, 08, 09, 10, 11, 25. Images, volumes, networks and stacks: `ctr-images.md`.

## State
| Feature | State | Missing |
|---|---|---|
| CTR-02 Install an engine | partly | without root (the helper list is closed) |
| CTR-05 Create, CTR-08 Shell, CTR-10 Change, CTR-11 Remove | complete | |
| CTR-09 Limits | complete | – (the alert is the rule `container-near-its-limit`, `alr.md`) |
| CTR-12 Fetch | partly | check of signatures, alternatives for another processor |
| CTR-13 Build | partly | other processors, shell at a failed step |
| CTR-14 Images, CTR-16 Updates | complete | |
| CTR-17 Registries | complete for 1.0 | cloud link is 1.x; password file of `root` |
| CTR-18 Volumes | complete | – |
| CTR-19 Files of a volume | complete | – (Files lists the volumes and opens them here) |
| CTR-20 Networks, CTR-21 and CTR-22 Stacks | complete | |
| CTR-24 Clean up | complete | – |
| CTR-25 Checks | complete | |

Tests with real Docker: `tools/vm testroot ./internal/broker/`. On an installed package: `web/e2e-real/containers.spec.ts` passes with Docker on Ubuntu 24.04; not yet tried with Podman, which needs a system that brings version 5, such as Debian 13.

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
- Which volumes a backup holds stands in `ctr-images.md`, "Backups of volumes".
