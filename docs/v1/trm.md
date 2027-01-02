# Terminal (TRM-04, 05, 07, 08, 09, 10, 13, 14, 16)

App `terminal` (`web/src/apps/terminal`), screen in `web/src/shared/terminal`. `openApp('terminal', …)` understands `{ folder }`, `{ shell }`, `{ profile }`, `{ share }` and `{ dialog }` (`history`, `profiles`, `remotes`, `elevate`).

## State
| Feature | State | Missing |
|---|---|---|
| TRM-04 Continue elsewhere | complete | – |
| TRM-05 Search and save output | complete | folding successful commands away: xterm.js cannot hide lines |
| TRM-07 Follow links | partly | in the shell of a container only addresses are links, not paths (the app Containers would have to hand over the container) |
| TRM-08 Command history | partly | "all servers" waits for FLT |
| TRM-09 Elevated shell | partly | the countdown stands in the terminal, not on the whole desktop; approval by a second person follows the general policy |
| TRM-10 Other machines | partly | linking with a server that has NOVA waits for FLT |
| TRM-13 Profiles | complete | the font "symbols" uses what the device has |
| TRM-14 Bell | complete | – |
| TRM-16 Tidy up | complete | – |

Marks of commands (beginning, end, folder) need bash 4.4, zsh or fish. Without them stepping between commands, the history, "tell me when it ends" and typing of snippets are not offered, and the page says so.

## Actions
| Action | Right | Risk |
|---|---|---|
| `terminal.preview`, `.output`, `.cover`, `.paths`, `.history`, `.profiles`, `.profile.versions`, `.shares`, `.shared` | `terminal.use` | reads |
| `terminal.save`, `.share`, `.unshare`, `.bell`, `.history.forget`, `.history.remember` | `terminal.use` | change |
| `terminal.profile.save`, `.look`, `.remove`, `.return`, `.restore` | `terminal.use` | change |
| `terminal.remotes`, `.remote.import`, `.save`, `.remove`, `.open`, `.trust`, `.key.make`, `.key.bring`, `.key.remove` | `terminal.ssh` | change, destroy for `.key.remove` |
| `terminal.elevate`, `.elevate.extend`, `.elevate.continue` | `terminal.elevated` | critical, with a fresh identity |
| `terminal.elevate.look`, `.recordings` | `terminal.elevated` | reads |
| `terminal.end` | `terminal.use` | disrupt |
| `terminal.everyone`, `.endOther` | `people.manage` | reads / disrupt |

Streams: `terminal.attach` (the shell; `take` closes the other views, `fit` says whose window decides), `terminal.recording`.
Events: `terminal.opened`, `terminal.closed`.
Settings: `trm.command-history`, `trm.record-raised-shells`, besides those of the Alpha.

## Records of Core
`trm_shells`, `trm_arrangements`, `trm_past` (one sealed key for each person; the history itself lies sealed in the folder of the account), `trm_profiles`, `trm_profile_versions`, `trm_profile_looks`, `trm_profile_seen`, `trm_connections`, `trm_ssh_keys` (sealed), `trm_raised`, `trm_shares` (sealed, secrets covered). Recordings of elevated shells are sealed files.

## Operations of the worker
`term.open`, `.attach`, `.list`, `.info`, `.set`, `.release`, `.end`, `.tail`, `.save`, `.paths`, `.bell`, `.type`, `.extend`, `.history`, `.forget`, `term.ssh.trust`, `.keys`, `.import`. The privileged helper has no operation for terminals: `docs/decisions/terminal.md`.
