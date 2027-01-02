# Updates, health, safe mode, repair and facts for support (UPD-03, 05, 06, 07, 10 and INS-15)

The page *Updates* has two parts: *Versions* (right `server.update`) and *Health* (right `server.settings`). Reasons for the decisions: `docs/decisions/updates.md`.

## State
| Feature | State | What is missing |
|---|---|---|
| UPD-03 Choose a channel | complete | – |
| UPD-05 See the health of NOVA itself | complete | – |
| UPD-06 Start in safe mode | complete | – |
| UPD-07 Go back to an earlier version | complete | The system's package manager can still raise NOVA: holding a package is no action of the helper. |
| UPD-10 Collect facts for support | complete | – |
| INS-15 Repair an installation | complete | – |

Trials on an installed package: `web/e2e-real/upd.spec.ts`, not yet run.

## Actions
| Action | Feature | Input | Note |
|---|---|---|---|
| `upd.channels`, `upd.set-channel` | UPD-03 | –, `channel` | changing has no question, because it installs nothing |
| `upd.look-back` | UPD-07 | `version` | tries the earlier version with a copy of the records; a few seconds |
| `upd.back` | UPD-07 | `version`, `records` (`translated`, `of-then`), `reason`, `hole` | Critical, fresh identity, typed version; answers with a job |
| `upd.go-on` | UPD-07 | – | automatic updates work again after going back |
| `upd.self` | UPD-05 | `details` | `details` adds the last errors and asks the parts that sleep |
| `upd.restart-part` | UPD-05 | `part` | `broker`, `sender`, `data`, `names` only |
| `upd.safe-mode` | UPD-06 | – | reading only |
| `upd.repair-check` | INS-15 | – | reading only |
| `upd.facts.collect`, `.store`, `.list`, `.get`, `.delete` | UPD-10 | see `internal/modules/upd/facts.go` | nothing is stored before `store` |

For the console only (root): `upd.console-channel`, `upd.console-self`, `upd.console-safe-mode`, `upd.console-tunnel-only`.

Events: `nova.unhealthy` (kind `part`, once until the part answers again), `nova.downgraded`, `install.repaired`.

## Between modules
| Name | Form | Direction |
|---|---|---|
| `upd.channel` | `func() string` | offered |
| `upd.safe-mode` | `func() bool` | offered |
| `upd.facts` | `upd.SupportFacts` | offered to Help: files that a person has already read and stored |
| `modules.left-out` | `[]string` | offered by `internal/modules` |
| `ins.tunnel-only` | `func(context.Context) error` | used (offered by INS) when going back to a version with an attacked hole |
| `ins.public` | `func() bool` | used |
| `aut.missed` | `func(context.Context, time.Time, time.Time) ([]string, error)` | used (offered by AUT): schedules that did not run during safe mode, or only later |

## Channel (UPD-03)
The setting `ins.installation-channel` counts. The console asks Core and takes the channel of `release.json` if Core does not answer. A server never goes back because of a channel: a slower channel takes effect once it has caught up.

## Earlier versions (UPD-07)
The last three versions stay for 30 days, each with its package and the records of that time. Before anything changes, the earlier program reads a copy of the present records. If it can, the present records are kept (*translated*); otherwise only the records of that time are offered. The loss is counted in days, people, projects and entries of the audit log.

If the earlier version has a hole that is being attacked, a separate yes is needed, and NOVA is limited to the tunnel. The Updater closes the addresses in the records once more before that version starts (`Task.Tunnel`), so it also holds without Core.

Before the stored package is installed, its size and checksum are compared with those of the signed list (`Status.Sums`). The records of that time learn what was withdrawn since (`carry-records`, `internal/updater/carry.go`): people, rights, tokens, sessions, passwords and passkeys, invitations, addresses. If one of both fails, nothing or the present version runs.

```sh
sudo nova update --back                                  # the version before
sudo nova update --back --version 0.1.0 --records of-then --reason "..."
sudo nova update --back --version 0.1.0 --accept-hole
```

## Health (UPD-05)
Every minute each part gets a small real question. Parts that sleep are asked every 30 minutes or when somebody opens the details. The helper restarts a silent part if it is one of the four above; Core, the page and the helper itself are restarted by systemd. `nova check` shows the same as text.

## Safe mode (UPD-06)
```sh
sudo nova safe-mode                       # start it
sudo nova safe-mode --status
sudo nova safe-mode --on CTR              # one part after the other
sudo nova safe-mode --end --without CTR   # back to normal, CTR stays off
sudo nova safe-mode --allow CTR
```

It starts sign-in, files with the editor, terminal, settings, audit log and this page. NOVA can then only be reached through the tunnel. Shells, containers and projects keep running; schedules pause.

After three failed starts the fourth one is in safe mode by itself, except while an update is being watched: then the updater returns to the old version. A module that fails or panics while it starts is left out and named, unless it is sign-in or this page.

## Repair (INS-15)
```sh
sudo nova repair                          # only compares
sudo nova repair --files                  # puts files, accounts, folders and services back
sudo nova repair --files --put-back /usr/lib/systemd/system/nova-web.service
sudo nova repair --records                # also replaces damaged records by the last good copy
sudo nova repair --files --from nova-desktop_0.2.0_amd64.deb
```

- Only files of the install record are touched, and each new file must have the checksum of that record, wherever the package came from.
- An edited file stays until the person decides. Replaced files are kept for seven days in `/var/lib/nova/repair`.
- It waits for a running update, and stops if the disk reports errors.
- A missing master key is named and never made again.
- If nothing is wrong, nothing is written and nothing restarts.

## Facts for support (UPD-10)
Versions, states, changed settings and errors become text. Names, addresses and paths are replaced by marks that are the same everywhere in one package; secrets are removed. If the list of names cannot be read, nothing is collected. The person reads the text, takes out parts or lines, and only then a file is stored. NOVA sends it nowhere.

Errors come from Core's memory since its last start (300 lines) and from failed jobs. The journal is not read.

## Limits
- The package manager is not stopped from updating NOVA after going back. By hand: `sudo apt-mark hold nova-desktop`.
- The extensions named in UPD-07 do not exist in NOVA yet, so nothing is paused there.
- Repairing needs root on the console; the page only compares.
- When the updater asks for versions, its User-Agent names the channel of the package, not the one that was chosen.
