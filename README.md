# NOVA

> **Alpha. Not for important servers.** Records, commands and file formats can still change, and parts of the specification are missing. Try it on a server that you can lose, and keep a way in by SSH.

NOVA is a desktop in the browser for your own Linux server: files, terminals, services, disks, monitoring and more. It runs on the server itself, needs no cloud account and opens no port to the network.

## What it does to your server

- One package, `nova-desktop`, with the program `nova`, its small helper for shells and some systemd units. Nothing else is installed.
- It listens only on `127.0.0.1` (8443 for the desktop, 8444 for previews). You reach it through an SSH tunnel.
- The part that faces the browser has no rights. The part that decides has no network. The part with rights offers a closed list of actions.
- SSH, the firewall, containers, databases and websites stay as they are.
- `sudo nova remove` takes it away again, and nothing but NOVA.

## Try it

There is no public package source yet. Build the packages yourself, then follow [Installation](docs/operations/installation.md):

```sh
make packages          # needs Go and Node; writes deb and rpm to dist/
```

Meant for Ubuntu 24.04 and 26.04, Debian 12 and 13 and Amazon Linux 2023, on amd64 and arm64, with systemd and at least 1.5 GB of memory. So far the whole life of an installation was tried on arm64: on a machine with Ubuntu 24.04, and in containers with systemd for Debian and Amazon Linux. The CI covers the rest.

## Running it

[Installation](docs/operations/installation.md) ·
[Backup](docs/operations/backup.md) ·
[Update](docs/operations/update.md) ·
[Going back](docs/operations/return.md) ·
[Removal](docs/operations/removal.md) ·
[Troubleshooting](docs/operations/troubleshooting.md) ·
[Release keys](docs/operations/release-keys.md)

## Working on it

`make help` lists the targets, `make dev` starts all parts below `./.dev` without root. Read [CONTRIBUTING.md](CONTRIBUTING.md) first. Report holes as described in [SECURITY.md](SECURITY.md), never in a public issue.

## Licence

[AGPL-3.0](LICENSE). The descriptions of the interfaces, against which others write programs, are under [Apache-2.0](LICENSES/Apache-2.0.txt).
