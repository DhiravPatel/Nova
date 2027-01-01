# Installation

> Alpha: only on a server that you can lose.

## What you need

Ubuntu 24.04 or 26.04, Debian 12 or 13, or Amazon Linux 2023, on amd64 or arm64, with systemd, root rights and SSH. 1.5 GB of memory; with less the check warns or stops, and `--low-memory` accepts a little less.

## With the script

```sh
curl -fsSLO https://PLACEHOLDER.invalid/install.sh    # the project has no address yet
less install.sh
sudo sh install.sh
```

The script shows its plan first and asks. It checks the server, adds the signed package source with a key that is valid for this source only, and lets apt or dnf install `nova-desktop`. A download that broke off does nothing.

| Option | Meaning |
|---|---|
| `--yes` | do not ask, for automation |
| `--version X.Y.Z` | an exact version |
| `--strict` | every warning stops |
| `--low-memory` | accept a server that is a little too small |

`NOVA_REPOSITORY=https://mirror.example/nova` uses a mirror.

## With a package you built

```sh
make packages VERSION=0.1.0                     # on your computer
sudo apt install ./nova-desktop_0.1.0_amd64.deb # on the server; or: sudo dnf install ./nova-desktop_0.1.0_amd64.rpm
```

Such a build has no key for the list of versions, so it does not find updates by itself.

## Become the owner

The installation prints a code that works once, and two steps:

```sh
ssh -N -L 8443:localhost:8443 -L 8444:localhost:8444 you@server   # on your own computer; leave it open
```

Then open `http://localhost:8443` and enter the code. A new code: `sudo nova claim-code`. The second port carries the previews of your applications. It has to be 8444 on your computer too, so previews work for one server at a time; leave that part out for a second server.

NOVA opens no port to the network. Do not publish 8443 yourself.

## What was added

- The programs `/usr/bin/nova` and `/usr/bin/nova-keeper` (small, one runs for every shell), `/usr/bin/nova-copies` (reads backups without NOVA), units `nova-*` `nova.slice` and `novabuild.slice` in `/usr/lib/systemd/system`
- `/etc/nova` (settings of the installation), `/var/lib/nova` (records), `/run/nova` (sockets), `/run/nova-builder` (name servers for builds)
- Accounts without sign-in: `nova-web`, `nova-core`, `nova-engine`, `nova-sender`, `nova-data`, `nova-names`, `nova-ext`
- The package source and its key

Everything is written down in `/var/lib/nova/install.json`; the removal takes away exactly that.

| Part | Account | Can do |
|---|---|---|
| nova-web, nova-preview | nova-web | talk to the browser and to Core, nothing else |
| nova-core | nova-core | decide and keep records; no network |
| nova-helper | root | a closed list of actions for Core; runs on demand |
| nova-broker | nova-engine | talk to the container engine; runs on demand |
| nova-sender | nova-sender | send messages out; runs on demand |
| nova-data | nova-data | hold connections to databases; runs on demand |
| nova-names | nova-names | ask name servers and certificate authorities, open addresses of this server; writes only `/var/lib/nova-entrance`; runs on demand |
| nova-builder@… | a new one for each build | run the steps of a build; no files of the server, the internet without this server and private networks; everything is thrown away |
| nova-builder-border | root | before each build: write the name servers for builds, close the addresses of this server to them; takes no input |
| nova-worker@NAME | the person | their files and terminals, with their own rights |
| nova-updater | root | check, exchange and return versions; runs on demand |

## Checking

```sh
sudo nova check                     # the server and all parts, changes nothing
systemctl status 'nova*'
curl http://127.0.0.1:8443/api/v1/hello
```

## Images of machines

Install with `NOVA_IMAGE=1` in the environment. Accounts and units are prepared, but keys, records and the code are made at the first start of each copy, so that no two servers share a key.
