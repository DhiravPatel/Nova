# Open points between modules

Collected from the reports of the module work. Closed points are removed, not ticked.

## To build or connect
- Monitor and search names: `ctr.labels`, `svc.labels`, `prj.labels`. Search providers for projects, services, containers, settings.
- FIL marks for projects; warnings for container and database folders.
- EDT and TRM: choice of a project once PRJ exists; a shell in a container is CTR and not Alpha.
- IAM-06-E1 hint about unsaved text; PRM-02-T06 list of programs still running after relinking.
- INS-12: the check from outside is missing.
- INS-06, 08, 09, 10 (`docs/v1/ins-connection.md`): a client certificate as an extra gate is not built; the firewall of the server is only looked at (`sec.doors`) and opened in the Security Center; the firewall and reserved addresses of a provider need CLD; previews stay with the tunnel until they have a second name (`docs/decisions/preview-origin.md`); ports below 1024 are not possible on a private network; the session tunnel of a provider (INS-11) belongs to a later release.
- INS-13: AUT can mark adopted scheduled tasks with `ins.found` (`docs/v1/ins-found.md`); Domains shows existing sites as before, without a mark for adopted ones.
- Shell: retry of failed jobs; summary after a restart of the server.
- `/etc/profile` may reset the PATH of a project in a terminal (RUN-02).
- RUN-04, 05, 06, 08 (`docs/v1/run.md`): SEC and DEP can read `run.weaknesses`, SEC and PRJ `run.support` (not connected yet); EDT does not yet use the environment for completion; STO can take `runtimes.unused` into its clean-up; a container with limited rights is only suggested in words; upgrades on a branch exist for npm and pip only.

- 64 of the 182 settings of the catalogue are defined nowhere. Most belong to features of later stages. To decide for the Alpha: `iam.lock-the-screen-after`, `trm.command-history`, `log.keep-logs`, `log.size-for-each-source`, `prv.warn-about-open-ports`, `svc.restarts-allowed`, `ins.local-address-family`, `set.time-zone-of-the-server`, `set.message-at-sign-in`. The settings `dsk.*` exist in the desktop's own record. A test keeps texts of all defined ones complete.
- Containers: an engine without root (CTR-02) needs accounts and personal services, which the closed helper list does not name; the alert at 90 % of a limit (CTR-09) needs a rule in ALR for single containers.
- CTR and LOG: `prj.folders` and `Stored` wait for other modules; "Show anyway" is absent; restart loops are marked but not stopped; the cloud description service is only hinted.
- First run: ask about usage data (`settings.usage.get` / `.set`).

- Audit sentences and the interface when a safety record is damaged (the helper answers with what it can read).

- UPD and INS-15 (`docs/v1/upd.md`): after going back, the package manager can still raise NOVA, because holding a package is no action of the helper; `aut.missed` and `ins.tunnel-only` are used once their modules offer them; the updater's User-Agent names the channel of the package.
- UPD: an `apt` or `dnf` upgrade copies the records but does not return by itself; UPD-09 in the updater is not built. INS-16-E1 names running programs of projects, but does not yet ask about them separately.
- `make holes` and `npm audit` are part of the last check. dompurify is raised by an override in web/package.json; remove it once monaco-editor asks for a clean version itself.

- PRJ: members of a project (PRJ-07), so Operators and Viewers see no foreign projects; own order of sections; choice of environment; on the project page releases and latest errors.
- SCR: a settings file made from a template with places for secrets; a whole `.env` handed over as a file in memory; prints of secrets in the logs of containers and services (programs of projects and all of NOVA's own records are covered); GIT and ALR still seal their access data themselves; changing the master key (SCR-10) is a step of its own, because sign-in, alerts, drafts and the audit log use it, too. It is part of every backup, closed with the backup key.
- BKP: own steps before and after a copy; volumes of containers; trying a whole restored project in a sandbox; owners by name, access lists and hard links; a snapshot of the disk; the guided way for a whole server (BKP-10) and BKP-13 belong to a later release. UPD and the deletion of projects do not yet ask `plans.Module.Before` for a copy.
- BKP-08: exact time from kept changes (needs preparation in the plan, not offered); the notice page during an exchange (with DEP); a restored MongoDB is removed with its own programs; databases on other machines are not copied.
- DBS: exports above the limit are refused until approvals exist (PRM); connected storage is no target for exports; an import from an SQL file or into a MyISAM table has no way back. PostgreSQL 13 and 15 to 17 and files of 20 GB and more were not tried yet.
- DBS: a running `databases.rows` is not stopped when the window closes; it ends at the time limit. `DBS-14-E1` speaks of an approval, which comes with PRM.
- DBS dialects: all tests ran on MariaDB 10.11 and on 11.8 in a container; it shows no waits for table locks and its mark of a changed structure has whole seconds; MySQL loses `INVISIBLE` and `SRID` when a column is changed, and has no end date and no handover of accounts; slow queries of PostgreSQL are only tested where they are not recorded.
- DBS servers: Valkey and Redis can be installed but no copy can be loaded back; MongoDB as a service is only found; NOVA cannot admit itself into containers it did not make; on AlmaLinux 9 PostgreSQL 13 gives only administrators' rights; a restored database does not carry an ICU locale. Not tried: Debian itself, SELinux enforcing, x86, a crash in the middle of an installation.
- DBS page: no marks of events in the health graphs; the button for the firewall asks for an app `firewall` (`web/src/apps/databases/HomeWay.tsx`), and must open `openApp('security', { section: 'firewall', port, proto })`; `lines` JSON is not offered for exports; signs that the encoding cannot hold are not reported for downloads.
- Specification, chapter 3.5: the list of helper actions lacks the six actions for databases. They need the examination by two people that the chapter asks for.
- PRJ-06: a separate right for values of production comes with PRM; the editor does not yet point out missing variables.
- GIT: content of LFS is only counted; no signed commits; merge conflicts are solved in a terminal.
- Tests of `internal/modules/dep` can leave a small test program running on a Mac after a normal end (seen after a run with `-race`).
- `internal/worker/git` tests take 81 s on a Mac (rule: 60 s).
- DOM: one certificate for each address; side doors are shown, not closed; nothing sends `project.archived` yet; an entrance state is refused above 7 MB; no action uninstalls a web server that NOVA installed; `dom.standard-protection-headers` is fixed.
- Releases: containers cannot reach databases that NOVA installed, because those listen only on 127.0.0.1 of the server; the point `container-address` warns before a release. A way in needs a decision (a relay inside the network of the container, or an address of the engine's network on which the database listens). No private images; the base image (FROM) is not compared with the allowed registries; kept folders that an image does not bring belong to root inside. Submodules that were never fetched become empty folders without a word. Static files have no list of packages.
- MON and ALR (`docs/v1/mon.md`, `docs/v1/alr.md`): `metrics.read` counts only for the whole server (`wholeYet` in `internal/core/rights.go`), so people with a role on single projects cannot open the monitor pages, although MON-08, 13 and 14 filter by project; to decide. CLD can offer `cld.machine` (kind, credit, prices), AUT `alerts.runbooks`. ALR-02 on log lines needs LOG. Not built: space on disk for each project, checks from another place (needs FLT), open connections before a program is ended, teams and escalation.
- To read line by line (MON-13, ALR): `internal/modules/mon/ask/ask.go`, `internal/modules/mon/checks.go`, `cmd/nova/sender.go`, `internal/modules/alr/own.go`, `internal/modules/alr/windows.go`, `internal/modules/alr/life.go`, `internal/modules/alr/remedy.go`.
- SEC (`docs/v1/sec.md`): PRV can show `sec.doors` and lead to the Security Center; DOM can ask it for ports 80 and 443; PRM should call `KeysOf` and `RemoveKey` when somebody leaves; ALR's way out for `door-open-to-the-internet` (`remedy.go`) can lead there. Missing: a checking point outside and linked servers (SEC-03, `sec.outside-check`), the firewall of a provider (CLD), sign-in pages of applications (SEC-06), UDP programs that listen.

- To read line by line (INS-06 to 10): `internal/web/door.go`, `internal/web/private.go`, `internal/modules/ins/profile.go`, `internal/modules/ins/profile_private.go`, `internal/helper/ins/private.go`, `internal/entrance/door.go`, `internal/modules/dom/own.go`.
- The helper has one more action for two people to examine: `ins.private` ("Start, stop" and "Switch the start on or off" for the one fixed service `nova-private.service`).

## To verify when everything is joined
- INS-06, 08, 09 and 10 on an installed package: `web/e2e-real/connection.spec.ts` was written and not yet run. By hand: a real domain and a real authority, a bare public address, a provider's firewall, a real Tailscale network (only a stand-in was tried), a real WireGuard card, a restart of the server while the private network is away, `nova remove` while NOVA has an own address.
- Containers (CTR-02, 05, 08 to 11, 25) on an installed package: `web/e2e-real/ctr.spec.ts` was written and not yet run. Installing an engine was tried in a container with systemd, never on a server with an installed NOVA: there the Broker has to start anew to join the group of the engine. Not tried: Debian, Ubuntu 26.04 and Amazon Linux.
- Images, volumes, networks and stacks (CTR-12 to 14, 16 to 22, 24) on an installed package: `web/e2e-real/ctr-images.spec.ts` was written and not yet run. Look into a volume first: the helper container mounts `/usr/bin/nova`, which only an installed package has at that place. Not tried: a registry with a password outside of a test, Podman, an update in the time window over a night.
- MON and ALR on an installed package: `web/e2e-real/mon.spec.ts` and `alr.spec.ts` were written and not yet run. By hand: the sign of life with a real service outside (ALR-09), and the memory of the sender, which stays awake while checks exist.
- INS-13 on an installed package: `web/e2e-real/found.spec.ts` was written and not yet run.
- RUN-04, 05, 06, 08 on an installed package: `web/e2e-real/run.spec.ts` was written and not yet run. By hand: *Check now* and *Update calendar* against the real osv.dev, cisa.gov, github.com and peps.python.org (all tests use local stand-ins); a disk with `noatime`; a trial of a real project.
- Memory of core after a password sign-in (83 MB seen; 47 MB after a passkey sign-in on the installed package). A shell's keeper needs 2.6 MB of its own (budget 3 MB), the keeper of a project part 4 MB.
- Ubuntu 26.04, amd64, the install script on dnf systems, the workflows on a code host.
- UPD-05, 06, 07 and INS-15 on an installed package: `web/e2e-real/upd.spec.ts` was written and not yet run. By hand: three failed starts of Core, `nova repair --records` with damaged records, going back over a change of the records, a real restart of a part by the helper.
- Changing a service from the interface on an installed package (in `nova dev` the helper has no root), and a real restart of the machine while a safety timer waits.
- Signed-in desktop under the real CSP of the Front Door, in Chromium, Firefox and WebKit.
- All Go tests on Linux (all pass on a Mac with `-race`; on Linux only the parts that need it were run).
- Journeys 2 to 5 of chapter 6.4 against an installed package, as a person does them in the page. Journey 1 passes: `web/e2e-real/installed.spec.ts`. The work behind 3 and 4 passes through the interface of the installed package: releases of a program, a static site and a container, with visitors, a bad version, a restart of NOVA, the way back and a crash, with Caddy from NOVA and beside an nginx (`web/e2e-real/releases.spec.ts`); an invitation with a new Linux account, its limits, a pause and leaving (`web/e2e-real/leaving.spec.ts`).
- Audit entry budget of 2 ms: kept one at a time (p95 0.6 ms), missed with 50 at once (p95 2.9 ms).
- Memory saved by the low-memory mode.
- Memory budgets of chapter 8.1 on the installed package.

- Backups: storage of a real provider and its object locks, NFS, SMB, btrfs, disks of many gigabytes. On an installed package they pass against an S3 server, OpenSSH and a second disk: `web/e2e-real/backups.spec.ts`, also for a lost server.

- Podman: tested only with recorded answers, never with a real Podman. Rootless engines cannot be reached.
- Domains: the budgets of 1 % of a core for the counter and 3 ms for the gate need the reference server (seen: 0.4 to 1 % quiet, below 1 ms median). A change takes 1.0 to 1.6 s with Apache (budget 1 s), and a test of the settings 5 to 7 s with 50,000 redirects in Caddy. Not tried: SELinux enforcing, `dnf`, the unit `nova-entrance-return.service` after a real power cut, live connections while Caddy reloads, AlmaLinux. An app that leads to another origin right after the password form may be stopped by Chrome (`form-action 'self'`).
- Domains run against an internet of its own (`test/linux/outside/outside.sh`, `web/e2e-real/domains.spec.ts`), never against a real authority. The first real certificate is a step for a person: rehearsal directory first.
- Releases: the Builder on Debian 12 and other kernels before 6.7 (`packages: true` is refused there); a resolver on 127.0.0.1; `internal/worker/run` on Linux; root tests of `internal/helper/entrance` with real installed web servers; Podman.

- SEC-02 to 06 on an installed package: `web/e2e-real/sec.spec.ts` was written and not yet run. By hand: a restart of the server while a change of the firewall or of SSH waits, and with doors that NOVA closed; firewalld (only recorded answers so far); AlmaLinux and Debian; a firewall with old iptables rules; the command from outside on a Mac and in Git Bash; keys from a real code host.

## Known limits, to be stated in the documentation
- Container guard: somebody who may write in a project folder can exchange a link between the check and the moment the engine opens the path (note in `guard.Facts`). Creating containers for others (Beta) must mount by volume.
- Starting an existing container is judged only by the border rules of chapter 3.6; other findings are shown and do not stop it.

- Previews: one port at a time per session; an open tab of an earlier preview shares the origin with the next one; another program on the same port finds the old storage; service workers are blocked; only one server at a time, because 8444 is fixed.

- The key for notices can announce a new key for versions (runbook 12), so whoever holds it can in the end deliver programs. Both keys need the same protection. A replaced key stays valid until the server runs a version without it.
- `nova-updater-check` talks to the internet as root, without capabilities and with write access only to the updater's folder; root trusts that folder.

- Install scripts of packages run without a sandbox where the kernel has no Landlock; the sandbox never limits the network. The Projects page says so before an installation.
- A pre-push hook of a project that the person trusts could ask for the access data of the same push.

- Secrets: a program can read what it was given, and so can every other program of the same Linux account. A secret that a program prints is hidden by NOVA, but not by other readers of the program's output. Terminals receive no secrets.

- Backups: whoever has all rights on the server can delete copies where the access data allow it. Lost words and a lost server together mean lost copies. See `decisions/backups.md`.
- Domains: Apache cannot ask the gate and gives no numbers; Traefik and web servers in containers are only looked at. After NOVA is removed nobody checks any longer whether folders shown by a Caddy that was there before got links in them. Lines the kernel drops are missing in the number of lost lines.
- Releases behind Caddy: a switch can end a few connections that begin in that moment (Caddy 2.6.2: 13 of 31,427 requests during six switches a run, none with the kernel setting `net.ipv4.tcp_migrate_req=1`, which NOVA does not set by itself because it counts for the whole server; Caddy 2.11.9: 49 of 34,368, and the setting does not help). `TestDEP07_T01_SwitchUnderLoad` therefore fails with Caddy 2.11.9. Open WebSockets are closed at every change of Caddy. nginx lost none; Apache lost none in the last runs, with one failure on a kept connection in an earlier one.
- Releases: a builder cannot connect to itself on 127.0.0.1. A health check cannot tell a release that listens only on ::1 from a stranger on 127.0.0.1 with the same port. With Apache a trial counts requests and not visitors. The build store of Docker is limited only by Docker's own rules.

## For people, not for tools
- Releases, line by line: `packaging/systemd/{nova-builder*,novabuild.slice}`, `internal/builder/{confine_linux,sys_linux,border,way,step,serve,pack,hide}.go`, `internal/builder/relocate/relocate.go`, `internal/broker/{release,release_run,release_build,release_source,release_trace}.go` with the changes in `containers.go`, `act.go`, `guard/settings.go`, `internal/worker/git/release.go`, `internal/worker/dep/{host,store,view,start,check,python,sql}.go`, `internal/worker/run/unit/keeper.go` (the end of a program), `internal/helper/entrance/{folder,apply,install}.go` (two people), `internal/modules/dep/{way,programs,triggers,end}.go`.
- Databases, line by line: `internal/db/judge/*`, `internal/db/wire/{settings,postgres,mysql,way,ssh,tls}.go`, `internal/db/{serve,session}.go`, `internal/db/dialect/{text,accounts*}.go`, `internal/db/recipe/*`, `internal/helper/dbs/*` and `internal/broker/{databases,copies,exec}.go` (two people), `internal/modules/dbs/{sessions,connect,accounts,places,restored}.go`, `packaging/systemd/nova-data.*`.
- Backups, line by line: `internal/vault/*` (encryption), `internal/carry/*` with the five operations `carry.*` that were added to the privileged helper (`folder.go`, `serve.go`, `internal/helper/helper.go`; two people), `internal/modules/bkp/plans/{key,targets,restore,run}.go`, `internal/worker/bkp/{write,place}.go`, `internal/worker/fil/aside.go`, `cmd/nova-copies/*`.
- Secrets, line by line: `internal/modules/scr/{store,hand,change,files}.go`, `internal/worker/run/unit/{hand,keeper,start}.go`, `internal/worker/scr/scr.go`, `internal/redact/prints.go`, `internal/core/{idem,kernel}.go`, `internal/modules/prj/variables.go`.
- Copies of static releases, line by line, because root reads files of an account: `internal/helper/entrance/publish.go`.
- People, line by line, two persons: `internal/helper/prm/ops.go`, `internal/helper/prm/prmapi/api.go`; one person: `internal/core/rights.go`, `internal/modules/prm/{reach,upgrade,invite,leave}.go`, the triggers in `internal/modules/iam/schema.go`.
- Git and packages, line by line: `internal/worker/git/{check,cmd,access,sync,commit}.go`, `internal/worker/run/{deps.go,unit/*,rt/install.go,unpack/*}`, `internal/worker/prj/{static,folder}.go`, `internal/modules/prj/{store,delete,templates}.go`.
- Versions and weaknesses, line by line: `internal/worker/run/{env,usage,trial,upgrade}.go`, `internal/worker/run/environment.py`, `internal/worker/run/weak/{source,locks}.go`, `internal/worker/run/cal/cal.go`, `internal/updater/signed.go` (new kind), `internal/modules/run/{support,unused,weakness,branch}.go`.
- Updater and installer, line by line: `internal/updater/*`, `internal/install/*`, `packaging/systemd/*`, `packaging/scripts/*`, `packaging/install.sh`.
- Repair, safe mode and facts, line by line: `internal/repair/*`, `internal/updater/earlier.go`, `internal/helper/{ins/repair,upd/ops}.go` (two people), `internal/safemode/*`, `internal/core/safe.go`, `internal/modules/safe.go`, `internal/modules/upd/{marks,facts}.go`.
- Previews, services and safety timer, line by line: `internal/preview/{preview,proxy}.go`, `border.js`, `internal/modules/prv/{open,border,conflict}.go`, `internal/helper/{svc,safety,prv}/*`, `internal/modules/svc/units/{vital,bus}.go`, `web/src/apps/previews/{border.ts,Preview.tsx}`, `cmd/nova/safety.go`.
- Images, volumes, networks and stacks, line by line: `internal/compose/*`, `internal/broker/{stacks,images,registries,volumes,networks,clean}.go`, `internal/broker/looker/*`, `cmd/nova/looker.go`, `internal/modules/ctr/{stacks,registries,updates,volumes,clean}.go`. Two people for `looker` and `volumes.go`, because they read and write files of other owners as root inside a container.
- Creating and changing containers, line by line: `internal/broker/{plan,make,replace,remove,try,shell}.go`, `internal/broker/guard/{guard,settings}.go`, `internal/modules/ctr/{make,change,shell}.go`. Two people, because three operations were added to the privileged helper: `internal/helper/pkg/engine.go`, `internal/helper/pkg/pkgapi/engine.go` and the embedded key `internal/helper/pkg/docker.asc`.
- Container guard and engine access, line by line: `internal/broker/guard/*`, `internal/broker/{engine,act,containers}.go`, `internal/broker/api/ask.go`, `internal/helper/log/*`, `internal/redact`, `internal/modules/ctr/rules.go`, `internal/modules/log/follow.go`.
- Line-by-line examination of sign-in, tickets, helper, guard, preview gate, updater (lists in the module reports).
- Final name, domain, code host, release keys, security contact.
- Real delivery of an alert by email and webhook; physical security keys; Safari on a Mac and a phone.
- Domains, line by line: `internal/helper/entrance/{sealed_linux,folder,apply,keys,install,join,leave,lend}.go` and `internal/helper/outside/*` (two people), `internal/entrance/{path,check,read,render,nginx,caddy,apache}.go`, `internal/preview/gate/{gate,check,pages}.go`, `internal/names/wire/{guard,order,authority}.go`, `internal/modules/dom/{planner,targets,gate,folders}.go`, `packaging/systemd/nova-{names,helper,preview}.service`.
- Security Center, line by line (two people): `internal/helper/sec/*`, `internal/helper/sec/fw/*`, `internal/helper/sec/secapi/*`, `packaging/systemd/nova-firewall.service`; one person: `internal/modules/sec/{firewall,ssh,keys,blocks,changes,doors}.go`, `internal/modules/iam/addresses.go`, `internal/worker/sec/ops.go`, `web/src/apps/security/newkey.ts`.
