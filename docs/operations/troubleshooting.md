# Troubleshooting

Begin here. It changes nothing and names the part with a problem:

```sh
sudo nova check
sudo journalctl -u 'nova-*' -b -n 100
```

| What you see | Why, and what helps |
|---|---|
| The browser says “connection refused” | The SSH tunnel is closed. Start the `ssh -N -L …` command again and leave it open |
| `bind: Address already in use` at the tunnel | Something on *your* computer uses 8443, often another tunnel. End it |
| The code is refused | It works once and for 30 minutes. `sudo nova claim-code` makes a new one |
| “This server already has an owner” | Somebody claimed it. Locked out: `sudo nova recover`. Not you: treat the server as compromised |
| The installation waits | Another program (often the automatic updates) uses the package manager. NOVA waits up to ten minutes. `ps aux \| grep -E 'apt\|dpkg\|dnf'` shows it |
| “cannot reach the download address” | Firewall of the provider or a proxy. Use a mirror with `NOVA_REPOSITORY` |
| Too little memory | Close something, or accept it with `--low-memory` |
| The list of versions “was last seen … days ago” | The server cannot reach the source. Upload the signed list under *Updates* |
| An update returned | `sudo nova update --status` says why; details: `sudo journalctl -u nova-updater`. The old version runs on |
| A part restarts again and again | `systemctl status nova-core`, then `sudo nova setup`, which restores folders, accounts and units and may be repeated |
| `apt install nova…` offers something else | The package is called `nova-desktop`. *Nova* in Debian and Ubuntu is a part of OpenStack, and the two cannot be installed together, because both have `/usr/bin/nova` |
| The connection check in the desktop calls the front door “broken”, but you are using it | Known in this version: Core has no network and cannot try the port itself. `sudo nova doctor` on the server is right |
| Containers are not shown | `sudo systemctl status nova-broker`. The account `nova-engine` joins the group `docker` when the broker starts |

Before you send logs to someone, read them: they contain names of people, files and servers.
