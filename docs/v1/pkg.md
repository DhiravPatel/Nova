# Packages and system updates (PKG-01 to PKG-06, PKG-08)

App `packages`, tabs `updates`, `software`, `restarts`, `sources`, `automatic`, `history`. NOVA keeps no list of packages of its own: apt or dnf is asked each time. `openApp('packages', { tab: 'software', view: 'sources', find: 'git' })` leads to a package.

## State
| Feature | State | Missing |
|---|---|---|
| PKG-01 Search and install | complete | the three seconds for the preview were not measured on the reference server |
| PKG-02 Remove | complete | the data that stay are named with size and age; a copy of them is not offered here, only the copies of projects |
| PKG-03 See updates | complete | "attacked now" needs SEC-08, which can provide `sec.attacked`; until then nothing is claimed |
| PKG-04 Install with a net | partly | a restore point of the disk or of the cloud (CLD and STO do not offer one). Instead: copies of the projects concerned, and the way back to versions that the source still has. The page says so |
| PKG-05 Automatic updates | partly | NOVA shows, watches, reports and switches it on or off (apt). **Which, when, what to leave out and whether to restart cannot be set**: they are settings files of the system, and the closed list of the helper (chapter 3.5) has no action for them. The page shows the commands. The settings `pkg.automatic-updates`, `pkg.update-window`, `pkg.restart-after-updates` are therefore not offered |
| PKG-06 What needs a restart | complete | – |
| PKG-08 Package sources | complete | on dnf, tried with recorded answers only |

`pkg.longest-hold` belongs to PKG-07 (hold a package back), which is not part of 1.0.

## Actions
| Action | Feature | Right | Risk |
|---|---|---|---|
| `packages.overview`, `.updates`, `.changes` (`name`), `.installed`, `.search` (`text`, `from`), `.history`, `.run` (`id`), `.restarts` (`show`), `.sources`, `.read-key` (`key`) | 01–08 | `packages.read` | reads |
| `packages.refresh` | 03 | `packages.read` | change, without a question |
| `packages.preview` (`do`: `install`, `update`, `remove`, `back`; `packages`) | 03 | `packages.read` | reads; its answer has an `id` that is valid for an hour |
| `packages.install` (`plan`, `name`, `start`) | 01 | `packages.install` | critical |
| `packages.update` (`plan`, `name`, `restore`, `settings`, `keep`) | 04 | `packages.install` | critical |
| `packages.finish` | 04 | `packages.install` | critical; completes what was interrupted |
| `packages.remove` (`plan`, `name`, `anyway`) | 02 | `packages.remove` | destroy |
| `packages.automatic` (`plan`, `name`) | 05 | `packages.auto` | critical |
| `packages.renew` (`units`) | SVC-02 | `services.control` | disrupt; restarts one after another and stops at the first that does not come back |
| `packages.source-add`, `.source-remove`, `.source-restore` | 08 | `packages.sources` | critical |

Changes answer with a job (`packages.run`). A change always belongs to a preview: the helper calculates it again and refuses if anything differs (`PKG-CHANGED`).

Events: `package.installed`, `package.removed`, `package.source-added`, `update.available`, `update.finished`, `update.automatic-run`, `restart.required`. Alerts: `urgent-security-update`, `restart-is-overdue` (after 14 days).

## Records
Core: `pkg_runs` (the last 500 changes), `pkg_facts` (when the sources were asked, since when a restart is due). Helper: `/var/lib/nova/packages/run.json`, the present or last change, written only by the run itself; `kept/` holds settings of removed packages for 30 days.

## Operations of the privileged helper (`internal/helper/pkg`)
| Operation | Does |
|---|---|
| `pkg.look` | state, installed, updates, changes, search, sources, and programs that use replaced files |
| `pkg.refresh` | asks the sources |
| `pkg.preview` | has apt or dnf calculate; changes nothing |
| `pkg.apply` | carries out a shown plan in `nova-packages.service`, which goes on without NOVA |
| `pkg.source.add`, `pkg.source.remove` | a source with its own key file; from the start it may only bring its own packages |

`pkg.engine.*` in the same folder belongs to CTR-02 (`ctr.md`).

## For other modules
- `core.Use[*pkg.Module](k, "packages")` with `Packages(c, names)` makes a preview for libraries that somebody needs (RUN-01). The person confirms it here.
- `core.Use[func(context.Context) map[string]bool](k, "sec.attacked")`: provided by SEC-08, names packages with a hole that is being used.
- An update opens a quiet time of the alerts (`alr.Pause`) for the services and projects that it interrupts. What is still broken at the end is reported then.
- If the server itself needs a restart, the page plans one with `server.power.set` (SVC-13) for the maintenance window.

## Rules
- PKG-R1: what is attacked comes first, then security, then the rest. PKG-R2: removals stand in the name that a person types. PKG-R3: a changed settings file stays, the new one lies beside it. PKG-R4: one change at a time (a lock of the kernel); it is never cut off, also not when NOVA ends.
- A new service waits until somebody has looked at it.
- Essential packages cannot be removed: the marks of the distribution and an own list.
