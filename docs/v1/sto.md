# Clean up, new disks, more space and swap (STO-03, 05, 06, 08)

The program *Disks* has the pages *Disks*, *What takes the space*, *Clean up* and *Swap space*. Reasons: `docs/decisions/disks.md`. Alpha part (list, map, full disk): `docs/api-files.md`.

## State
| Feature | State | What is missing |
|---|---|---|
| STO-03 Clean up with guidance | partly | Fetched packages are shown with size and command, but not removed: the closed list of the helper has no such action. The same holds for logs and caches outside the own account. Docker is shown with its size and cleaned in Containers; old releases, runtimes and logs are links without a size. |
| STO-05 Add a new disk | partly | After adding, moving data is a link to the right program; nothing moves an engine's store or a database by itself. Only whole, empty disks are formatted, no single partitions. |
| STO-06 Enlarge a disk | partly | The next possible time at the provider, and enlarging there (CLD-06, 1.x). The snapshot is recommended in words. |
| STO-08 Manage swap | complete | – |

The setting `sto.emergency-reserve` is not built: `sto.reserve-build` takes no value, so the size stays 200 MB or 2 percent of the disk.

Trials on an installed package: `web/e2e-real/disks.spec.ts` passes, with a SCSI disk of the kernel (`tcm_loop` with a file behind it) as the second disk. `NOVA_SPARE_DISK=sda` allows it to add that disk, which erases it. Enlarging (STO-06) is not part of it.

## Actions
| Action | Right, class | Input → answer |
|---|---|---|
| `disks.devices` | `storage.read`, View | `{again?}` → blocks with content, mounts, `mark`, `grow`; kinds; places; swap; a week of swap use |
| `disks.add` | `storage.manage`, Critical, fresh | `{device, size, mark, kind, place, use?}` → job; the name to type is the device |
| `disks.mount` | the same | `{device, size, mark, place}` → job; keeps the content |
| `disks.unmount` | the same | `{place}`; the name is the place; content stays |
| `disks.grow` | the same | `{device, mark, place, more?}` → job; the name is the place; `more` 0 is everything |
| `disks.swap` | `storage.manage`, Change | `{size, rare}` → job with `before`, the way back; size 0 removes it |
| `disks.cleanup.look` | `storage.clean`, View | `{mount?, level}` → `{disk, items, partly?, possible, need, weekly}` |
| `disks.cleanup.run` | `storage.clean`, Destroy, fresh | `{mount, level, ids}` → job; the name is the mount |

`disks.cleanup.week` is started by NOVA itself (setting `sto.weekly-clean-up`, off): only caches, for each active person with `storage.clean`, once in seven days.
Jobs that change something hold the lock `disks`, so only one runs at a time.

Levels: `harmless` (caches), `sensible` (trash, old logs), `thorough` (large files that nobody changed or read for a year, never chosen beforehand). Items with `stays` are shown but refused by the worker: new files, files of a project, packages.

Events: `disk.added`, `disk.grown`, `disk.cleaned`. The catalogue has none for unmounting and swap; the audit log has both.
Open with `openApp('disks', {tab: 'clean'|'swap'|'map'|'rescue'})`.

## Records
Volatile only: `sto_swap` (least and most use for each hour, eight days), `sto_weekly` (last weekly clean-up).

## Operations
| Operation | Where | Checks |
|---|---|---|
| `sto.devices` | helper | reads only |
| `sto.format` | helper | size and mark as shown; empty at that moment; not mounted, in use, part of RAID, LVM or a cluster, not remote, not the system disk |
| `sto.mount`, `sto.unmount` | helper | an entry by UUID with `nofail`, tested before it counts; never the system disk |
| `sto.grow` | helper | partition, volume, file system in order; stops when something lies behind |
| `sto.swap` | helper | only NOVA's own file, 256 MB to 8 GB |
| `sto.tidy`, `sto.tidy-run` | worker, own account | the run searches again and removes only what it finds again under the same id |

`packaging/systemd/nova-helper.service` allows 64 MB of locked memory, because LVM holds itself in memory while a volume stands still.
