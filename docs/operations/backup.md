# Backup

This is about NOVA's own records: people, settings, history, audit log and keys. It does **not** contain your projects and databases.

## Going back to an earlier state on the same server

NOVA keeps checked copies of its records in `/var/lib/nova/core/copies`.

```sh
sudo nova records list       # the copies
sudo nova records copy       # make one now
sudo nova records restore    # back to the newest sound copy; --copy NAME for another one
```

Restoring stops NOVA for some seconds, and everybody signs in again. Files, projects, containers and open shells are not touched. The replaced records are kept, and the command says how to return to them.

These copies lie on the same disk and do not contain the keys. They do not help when the disk or the server is lost. For that, make an archive.

## An archive for another place

```sh
sudo systemctl stop nova-core.socket nova-core nova-web nova-preview   # terminals run on
sudo tar -C / -czf /root/nova-$(date +%F).tar.gz etc/nova var/lib/nova
sudo systemctl start nova-core.socket nova-core nova-web nova-preview
sudo chmod 600 /root/nova-*.tar.gz
```

**The archive contains `keys/master.key`, which opens all stored secrets.** Encrypt the archive before it leaves the server, and keep it apart from other backups.

NOVA also copies its records before every update, to `/var/lib/nova/updater`. That helps against a bad version, not against a broken disk.

## Restoring an archive

On the same or a new server, with the **same version** of NOVA installed (`nova version`):

```sh
sudo systemctl stop nova-core.socket nova-core nova-web nova-preview
sudo rm -rf /var/lib/nova/core /var/lib/nova/keys
sudo tar -C / -xzf nova-DATE.tar.gz --exclude=var/lib/nova/install.json --exclude=var/lib/nova/updater
sudo nova setup
sudo systemctl start nova-core.socket nova-core nova-web nova-preview
sudo nova check
```

Then sign in as before. Test this once before you need it.
