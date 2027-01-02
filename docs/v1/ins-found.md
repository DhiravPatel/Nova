# Find what already runs on the server (INS-13)

The page "What I found" is in Getting started. It is reached from the first steps (setting `ins.adoption-on-first-run`), from Projects ("Adopt what is here") and from Settings, For this server, Installation and first run.

## State
| Feature | State | What is missing |
|---|---|---|
| INS-13 Find what already runs on the server | complete | – |

Trial on an installed package: `web/e2e-real/found.spec.ts`, not yet run.

## Actions
All need `server.adopt` on the whole server. Programs cannot use them.

| Action | Input | Answer |
|---|---|---|
| `ins.found.watch` (stream) | `where` (`home`, `web`, `folders`), `folders`, `kinds`; nothing means home and web folders, and all kinds | the whole view after each change |
| `ins.found.again` | – | the person's searches begin anew |
| `ins.found.adopt` | `key`, `with` (keys of what belongs to it) | `adopted`, `project` |
| `ins.found.release` | `key` | `released` |
| `ins.found.ignore` | `key`, `on` | – |

Adopting and releasing are recorded in the audit log, because they write references. Searching is not.

A search belongs to one person and session. It goes on when the window closes, is kept for 30 minutes, and ends with the session. `adopt` and `ignore` accept only keys that this person's searches have shown. Names and paths never come from the browser.

## Where the facts come from
| Fact | Source | As whom |
|---|---|---|
| Folders, own scheduled tasks, `/etc/crontab`, `/etc/cron.d`, folders of services, own programs that listen | `ins.scan` in the worker (`internal/worker/ins`) | the person's Linux account |
| Ports, containers, services and timers, websites, databases | `ports.list`, `containers.list`, `services.list`, `domains.find`, `databases.find` | the person, with all checks of these actions |

There is no new action of the privileged helper. What a person may not see is named as missing, and nothing else waits for it.

The worker looks five levels deep, at 50,000 folders, 300 projects and 15 minutes at most. It follows no links and enters no other disks. Folders of the system are refused. It rests so that it needs less than a tenth of one processor.

Of a start line, a script or a scheduled task only the program and its folders leave the worker, never the arguments: they can contain secrets.

## From evidence to a proposal
Website → port → what listens there → service or container → folder → project. Each step is shown as a sentence. A project is *certain* if its files are clear, or if something uses its folder; *likely* if only files speak for it; a website is *uncertain* if nothing answers at its port.

Two configurations clash (INS-13-E3) if both want one port and at most one of them runs. Two that run side by side use different addresses and are in order.

## What adopting does
- A project: PRJ makes the entry with `projects.import`. What belongs to the project comes along as references.
- Everything else: one row in `ins_adopted`. No file is moved, and nothing is started or stopped.
- Event `resource.adopted` with kind, location and project, once for each thing.
- Releasing a project removes its references, and its entry if adopting had made it (`projects.forget`). PRJ refuses while the project runs.

A reference gives nobody a right. Modules ask `core.Use[…](k, "ins.found")`: `Placed(kind, location)` and `OnChange(fn)`. Containers, Services, Automation and Domains show the project there; the keys are built by `entrance.SiteKey` and `KeyOf` in `internal/worker/ins`, so that both sides agree. The locations:

| Kind | Location |
|---|---|
| `containers` | `docker/name`, or `docker/stack/project` for Compose |
| `services` | name of the unit; `personal/` before it for a service of the own area |
| `databases` | id of `databases.find` |
| `websites` | kind of web server, file and names |
| `schedules` | `timer/unit`, or file, time, account and program of a line |

## Limits
- The folder of a program of another account is known only through its service, its container or a path in its website.
- Changes of a service by drop-in files are not read.
- Tables that usual packages bring along (for example `sysstat`) are not proposed.
