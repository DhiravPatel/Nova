# How the programs of a project run

Decision: every part of a project runs below a small keeper of NOVA. Where the account has a systemd user instance, the keeper is a
transient unit `nova-part-<project>-<part>.service` of that instance; elsewhere it is a process group of its own.

| | Transient unit (chosen) | Child of the worker | Written unit file |
|---|---|---|---|
| Survives browser, Core and worker | yes | no | yes |
| Ends with all children | cgroup, nothing escapes | only the process group | cgroup |
| Memory limit | `MemoryMax` | none | `MemoryMax` |
| Leaves traces | none | none | a file for each part |

- The keeper holds the output (bounded), checks readiness, restarts with a growing pause and gives up after repeated crashes. NOVA reads
  its state from the keeper's folder after a restart.
- The keeper and the server for static pages live in the small program `nova-keeper`. The whole of NOVA brings about 6 MB of tables into
  every process, and one keeper stays in memory for each part.
- A unit of the person ends with their last session unless lingering is on, so NOVA switches it on for the account at the first start.
- Without systemd there is no memory limit, and a program that makes a session of its own can escape the stop. The monitor cannot name
  such programs either.
- Programs get `HOST=127.0.0.1` and `PORT`. A port is checked at the moment of the start, not only when it is reserved.
- Not chosen: root-owned units. They need the helper for every start and give code from outside a way to a program with root rights.

Checked in the Linux machine: stop with children, crash, end by the memory limit, restart of Core and worker with a surviving page, all six templates.

## Languages

Versions lie in `~/.local/share/nova/runtimes` of the person, although chapter RUN names a shared folder of root: this way downloading and
unpacking need no root rights and one account cannot change the programs of another. The price is space, once for each account.
Node.js comes from nodejs.org (checksum list with signature), Python from python-build-standalone (checksum), because python.org offers
no ready programs for Linux.

## Access data for Git

They reach Git only through a private socket (askpass). As soon as NOVA has any for a run, the list of credential helpers is emptied
(`credential.helper=`), because Git offers accepted data to every helper in the settings of the server and the person, and those write
them to a disk (GIT-R2). Without data from NOVA the person's own helper may answer, as in their terminal. The setting is given as an
argument: Git does not take settings from the environment along into the repositories inside. A transfer that says nothing for three minutes is ended together with
its helpers.
