# Open points between modules

Collected from the reports of the module work. Closed points are removed, not ticked.

## To build or connect
- Rescue banner on every page and at sign-in when the disk is full (STO-04 needs the shell; data from `sto.usage`).
- Hidden `.nova-part-*` files after a crash while saving or uploading: one clean-up for FIL and EDT.
- Alerts: check the assumed event fields `to`, `by`, `exitCode` against CTR and SVC; planned stops must not count as failures.
- Monitor and search names: `ctr.labels`, `svc.labels`, `prj.labels`. Search providers for projects, services, containers, settings.
- FIL marks for projects; warnings for container and database folders.
- EDT and TRM: choice of a project once PRJ exists; a shell in a container is CTR and not Alpha.
- IAM-06-E1 hint about unsaved text; PRM-02-T06 list of programs still running after relinking.
- INS-12: the check from outside is missing.
- Shell: retry of failed jobs; summary after a restart of the server.
- `/etc/profile` may reset the PATH of a project in a terminal (RUN-02).

- 64 of the 182 settings of the catalogue are defined nowhere. Most belong to features of later stages. To decide for the Alpha: `iam.lock-the-screen-after`, `trm.command-history`, `log.keep-logs`, `log.size-for-each-source`, `prv.warn-about-open-ports`, `svc.restarts-allowed`, `ins.local-address-family`, `set.time-zone-of-the-server`, `set.message-at-sign-in`. The settings `dsk.*` exist in the desktop's own record. A test keeps texts of all defined ones complete.
- CTR and LOG: `prj.folders` and `Stored` wait for other modules; "Show anyway" is absent; restart loops are marked but not stopped; the cloud description service is only hinted.
- docs/operations/backup.md still says that no restore command exists; `nova records restore` does.
- First run: ask about usage data (`settings.usage.get` / `.set`).

- Audit sentences and the interface when a safety record is damaged (the helper answers with what it can read).

- UPD: an `apt` or `dnf` upgrade copies the records but does not return by itself; INS-16-E1 and UPD-09 in the updater are not built.
- `make holes` and `npm audit` are part of the last check. dompurify is raised by an override in web/package.json; remove it once monaco-editor asks for a clean version itself.

- PRJ: members of a project (PRJ-07), so Operators and Viewers see no foreign projects; own order of sections; choice of environment; on the project page releases, latest errors and backups.
- GIT: content of LFS is only counted; no signed commits; merge conflicts are solved in a terminal.
- `internal/worker/git` tests take 81 s on a Mac (rule: 60 s).

## To verify when everything is joined
- Run `test/linux/cycle.sh` again with all modules, and use on the installed package: services, mounts, previews, messages, `sudo nova confirm`, the connection doctor (Core has no network, it reads the kernel's port list).
- Memory of core after a password sign-in (83 MB seen) and of `nova-keeper` (3.8 to 4.4 MB, budget 3 MB).
- Ubuntu 26.04, amd64, the install script on dnf systems, the workflows on a code host.
- Changing a service from the interface on an installed package (in `nova dev` the helper has no root), and a real restart of the machine while a safety timer waits.
- Previews through a real tunnel with both ports.
- `-race` for all packages; all Go tests on Linux; whole interface test run.
- Signed-in desktop under the real CSP of the Front Door, in Chromium, Firefox and WebKit.
- The five most important journeys of chapter 6.4 against an installed package.
- `nova records restore` on an installed package (stops and starts the systemd units).
- Audit entry budget of 2 ms: kept one at a time (p95 0.6 ms), missed with 50 at once (p95 2.9 ms).
- Memory saved by the low-memory mode.
- Memory budgets of chapter 8.1 on the installed package.

- Podman: tested only with recorded answers, never with a real Podman. Rootless engines cannot be reached.

## Known limits, to be stated in the documentation
- Container guard: somebody who may write in a project folder can exchange a link between the check and the moment the engine opens the path (note in `guard.Facts`). Creating containers for others (Beta) must mount by volume.
- Starting an existing container is judged only by the border rules of chapter 3.6; other findings are shown and do not stop it.

- Previews: one port at a time per session; an open tab of an earlier preview shares the origin with the next one; another program on the same port finds the old storage; service workers are blocked; only one server at a time, because 8444 is fixed.

- The key for notices can announce a new key for versions (runbook 12), so whoever holds it can in the end deliver programs. Both keys need the same protection. A replaced key stays valid until the server runs a version without it.
- `nova-updater-check` talks to the internet as root, without capabilities and with write access only to the updater's folder; root trusts that folder.

- Install scripts of packages run without a sandbox where the kernel has no Landlock; the sandbox never limits the network. The person is not told yet.
- A pre-push hook of a project that the person trusts could ask for the access data of the same push.

## For people, not for tools
- Git and packages, line by line: `internal/worker/git/{check,cmd,access,sync,commit}.go`, `internal/worker/run/{deps.go,unit/*,rt/install.go,unpack/*}`, `internal/worker/prj/{static,folder}.go`, `internal/modules/prj/{store,delete,templates}.go`.
- Updater and installer, line by line: `internal/updater/*`, `internal/install/*`, `packaging/systemd/*`, `packaging/scripts/*`, `packaging/install.sh`.
- Previews, services and safety timer, line by line: `internal/preview/{preview,proxy}.go`, `border.js`, `internal/modules/prv/{open,border,conflict}.go`, `internal/helper/{svc,safety,prv}/*`, `internal/modules/svc/units/{vital,bus}.go`, `web/src/apps/previews/{border.ts,Preview.tsx}`, `cmd/nova/safety.go`.
- Container guard and engine access, line by line: `internal/broker/guard/*`, `internal/broker/{engine,act,containers}.go`, `internal/broker/api/ask.go`, `internal/helper/log/*`, `internal/redact`, `internal/modules/ctr/rules.go`, `internal/modules/log/follow.go`.
- Line-by-line examination of sign-in, tickets, helper, guard, preview gate, updater (lists in the module reports).
- Final name, domain, code host, release keys, security contact.
- Real delivery of an alert by email and webhook; physical security keys; Safari on a Mac and a phone.
