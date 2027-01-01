# How releases are built, started and switched

Scope: DEP-01 to 12, 15, 18, 20, 22, 23 (release 1.0). DEP-13, 14, 16, 17, 19 and 21 are 1.x: not built and not shown.

## Who does what

| Work | Part | Why there |
|---|---|---|
| Records, order of the steps, decisions | Core, `internal/modules/dep` | the only place that knows rights, secrets and rules |
| Fetching commits, storing results, running folder and static releases, health checks | Session Worker of the project's account, `internal/worker/dep` | the repository, its access data and the folders belong to that account |
| Building folder and static releases | **Builder**, a new role `nova builder`, `internal/builder` | foreign code gets a fresh account, no files of the server and no way to its inner ports |
| Building and running images | Engine Broker, `internal/broker/release*.go` | the only part that speaks with the engine |
| Leading visitors to a release | DOM | target kind `release`; the switch is one exchange of the entrance |
| Asking the code host | Session Worker, `internal/worker/dep/host` | Core has no contact with the network |

## The Builder

`nova-builder.socket` has `Accept=yes`, so systemd starts one `nova-builder@.service` for each connection, with `DynamicUser=yes`: a fresh
account for each build, without any new action of the Privileged Helper. The service cannot see homes or NOVA's records, writes only below its
private `/var/tmp` (thrown away with the unit), and has limits for memory, processes and time.

- The network reaches the internet but no address of this server or of private networks (`IPAddressDeny`), except the name servers. Before
  the first step the Builder proves that for every address of this server: if a packet can be sent there, it refuses to build.
- The addresses of a server and its name servers change. So a small root step without any input (`nova-builder-border.service`) runs before
  each build. It closes the present addresses in `novabuild.slice` and writes the name servers for builds. It takes the servers behind the
  stub of systemd-resolved, because systemd knows no ports: behind 127.0.0.53 also answer the programs of this server that listen on every
  address. Only if there is no other server is the stub allowed, and then these programs can be reached.
- "Only sources of packages" is a unit of its own (`nova-builder-narrow@.service`) with a proxy in the Builder that opens connections to the
  hosts in `builder.PackageHosts`. A proxy is no border by itself: Landlock limits each step to the one port of the proxy, and a filter for
  system calls takes away everything but plain TCP. That needs Linux 6.7; on an older kernel such a build is refused, not widened. The
  proxy does not look into the encrypted connection, so it knows the host only by what the program asks for.
- A build cannot connect to itself by 127.0.0.1 either. Tools that start a server of their own while they build fail.
- The account must differ for each connection. systemd takes the name of the template for that, so the unit names the account itself
  (`User=novabld-%i`), and the Builder refuses if another build has the same one.
- Each step has its own control group with the limits of the build. Steps cannot write to control groups (Landlock), so they can neither lift
  a limit nor leave the group. Without Landlock the fixed ceilings of the unit still hold. After a step all processes of the account are killed.
- Python environments know their place. The Builder works at `builder.Prefix`; the worker calls `relocate.Relocate` after unpacking.
- Core relays the bytes. The Builder receives the files of the commit, the language versions and the kept store, and returns one archive
  with the result and one with the store. It never sees a path of the person.
- Only variables that were named for the build are handed over. Their values are hidden in the log, also in base64, URL and hex spelling.
- A container is built by the engine. The Dockerfile's steps run as the engine runs them; this page does not claim more.
- On a system without systemd (development on a Mac) the same code runs as a child process. It says so and is not a border there.

## A release

- Folder: `~/.local/share/nova/releases/<app>/<release>/`, read-only after storing, with the fingerprint of all files in the record.
  Programs run in it through the same keepers as projects (`unit`), under the project's account, each on a port of its own.
- Static: a folder of the same kind and no program. The entrance serves it.
- Container: an image, kept by its fingerprint. Its container publishes one port on 127.0.0.1 and nothing else.
- What must outlive a release (uploads, a database file) is named as a **kept folder** of the environment: a link into
  `~/.local/share/nova/releases/<app>/kept/<env>/` or a named volume. Without it a release would lose the uploads of the one before.
- The settings of the start (names, plain values, numbers of the versions of secrets) are stored with the release. The values of secrets are
  not; they are fetched again at each start (DEP-R4). Going back uses the version of that time or today's.

## The switch

1. Start the new release on a free port. 2. Healthy n times in a row. 3. DOM leads visitors over; this is one exchange with its own proof.
4. The old one finishes its requests, is standby for one hour, then stored. A trial with some visitors first uses the weights of DOM.
"Stop then start" shows the notice page of DOM meanwhile.

**Known gap: Caddy can reset a new connection during a switch.** At each reload Caddy opens a second socket on its port and closes the old
one, and Linux resets the connections that still wait in the queue of the old socket. Measured with Caddy 2.6.2 on a busy machine with new
connections all the time: 10 resets in 14 runs of 6 switches, about 23,000 requests in all. With the kernel setting
`net.ipv4.tcp_migrate_req=1` (Linux 5.14 and later), which moves these connections to the new socket, there were none in 14 runs. The setting
counts for the whole server and not only for Caddy, so NOVA does not change it by itself; whoever runs the server decides. nginx keeps its
socket and lost nothing. The load test (`TestDEP07_T01_SwitchUnderLoad`) tolerates exactly these resets, only with Caddy and only while the
setting is off.

**A second gap, only in newer Caddy.** Caddy 2.11.9 also ends some new connections without an answer (the visitor's side sees `EOF`) during a
switch. In 10 runs of 6 switches each: 49 of 34,368 requests with `tcp_migrate_req=0`, 66 of 28,156 with 1, so the kernel setting does not help.
Caddy 2.6.2 (Ubuntu 24.04) had none in 20 such runs. The cause is not known. The load test does not tolerate it, so it fails with Caddy 2.11.9.

One lock for each environment (`app:<id>:<env>`) holds from the first step to the last. The database also allows only one live release for
each environment.

After a restart of Core a run is judged by its last finished step: before the switch the new release is stopped and rejected; from the
switch on it is completed. Nothing is guessed: the entrance's present target decides which side it is.

## Automatic releases

The message of the code host only says "look": what is released is fetched with the server's own access. Without a reachable address NOVA asks
once a minute (`git ls-remote`). Only commits of the chosen branch or tags of the repository itself are built, never those of a fork (DEP-R5).
