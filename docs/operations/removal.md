# Removal

```sh
sudo nova remove
```

It shows what goes and what stays, and asks for the name of the server. Projects, containers, websites, databases, SSH and the firewall stay, and so do services and timers that you made with NOVA. Terminals inside NOVA end.

Programs of projects that you started in NOVA (such as a development server) run on until you stop them or the server restarts; after that nothing starts them again. The command names the accounts that have some. To end them, as that account: `systemctl --user stop 'nova-part-*'`.

| | NOVA's own records |
|---|---|
| `--data keep` (from the start) | stay in `/var/lib/nova`, readable for root only, and are deleted after 30 days (`--keep-days`). Installing again before that brings everything back |
| `--data export --to FILE` | settings and the audit log go to a file, then everything is deleted |
| `--data delete` | deleted at once. This cannot be undone |

`--yes` does not ask. If a run breaks off, run it again; it carries on where it stopped.

`apt remove nova-desktop` or `dnf remove nova-desktop` also works and keeps the records, but leaves the package source. `nova remove` is the complete way.

Only what is in the install record is removed. If something looks left over: `ls -d /etc/nova /var/lib/nova /run/nova; systemctl list-unit-files 'nova*'; getent passwd | grep ^nova-`.
