# Going back

A broken update returns by itself, see [Update](update.md). If a version works but you do not like it:

```sh
sudo nova update --back
```

or *Updates → Earlier versions*. The last three versions are kept for 30 days each.

NOVA first tries the earlier version with a copy of your records. If it can read them, the present records stay. Otherwise it offers **the records from that time** and says what would be lost: days, people, projects and entries of the audit log. Your files, containers, databases and services are not touched.

Afterwards NOVA does not update itself until you allow it again under *Updates*.

If NOVA does not start, or behaves strangely, try `sudo nova safe-mode` or `sudo nova repair` first, see [Updates](../v1/upd.md).

## By hand, if nothing answers

```sh
sudo nova update --status
sudo journalctl -u nova-updater -u nova-updater-resume -b
sudo systemctl start nova-updater-resume     # repairs an interrupted exchange
ls /var/lib/nova/updater                     # stored packages and copies of records
```

Last resort, with the package of the older version and its copy of the records:

```sh
sudo dpkg -i nova-desktop_OLD_amd64.deb      # or: sudo rpm -U --oldpackage nova-desktop_OLD_amd64.rpm
sudo systemctl stop nova-core.socket nova-core nova-web nova-preview
sudo install -o nova-core -g nova-core -m 600 /var/lib/nova/updater/before-OLD/records.db /var/lib/nova/core/records.db
sudo rm -f /var/lib/nova/core/records.db-wal /var/lib/nova/core/records.db-shm
sudo systemctl start nova-core.socket nova-core nova-web nova-preview
```
