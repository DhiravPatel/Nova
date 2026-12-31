# Backup

Projects, folders and NOVA's own records are best copied with a plan in the app **Backups**: encrypted, to another place, and tested. Keep the twelve words of the
backup key on paper, away from the server. Without them nobody can open the copies when the server is lost.

## The server is lost

You need a target of the copies and the twelve words.

1. Install NOVA on a new server and claim it.
2. Open **Backups**, add the target with its access data, and enter the twelve words. All copies that lie there appear. Repeat this for further targets.
3. Choose a copy and bring back the projects you need.

If people, settings and history of the old NOVA should return too, do the following after installing and **instead of claiming**, with the **same version** of NOVA. The objects of the target must lie
in a folder: a disk with copies does already (`nova-copies` on it), from object storage or an SSH server fetch them with any program.

```sh
nova-copies FOLDER                              # the copies; asks for the words
nova-copies FOLDER latest                       # the parts of the newest one
sudo nova-copies -x /root/back FOLDER latest 1  # the part "NOVA": master.key and records.db
sudo systemctl stop nova-core.socket nova-core nova-web nova-preview
sudo rm -f /var/lib/nova/core/*.db /var/lib/nova/core/*.db-shm /var/lib/nova/core/*.db-wal
sudo install -o nova-core -g nova-core -m 600 /root/back/records.db /var/lib/nova/core/records.db
sudo install -o nova-core -g nova-core -m 600 /root/back/master.key /var/lib/nova/keys/master.key
sudo systemctl start nova-core.socket nova-core nova-web nova-preview
sudo rm -r /root/back                           # it contains the key to all secrets
sudo nova check
```

Passkeys belong to the old address of the server. If the address is another one, sign in with a recovery code or run `sudo nova recover`.

### Databases without NOVA

A part of the kind “database” holds one file named `dump`, as the database's own program made it. After `nova-copies -x`, load it into a new, empty database of the same or a later version:

```sh
createdb shop && pg_restore --no-owner --dbname=shop dump     # PostgreSQL
mysql --binary-mode shop < dump                               # MySQL and MariaDB, after CREATE DATABASE shop
mongorestore --archive=dump                                   # MongoDB
```

For Valkey and Redis, stop the server, put the file in its data folder under the name of `dbfilename` (usually `dump.rdb`), and start it again. If it keeps an append-only file, switch that off for the first start.

The rest of this page is about NOVA's own records only: people, settings, history, audit log and keys. They do **not** contain projects and databases.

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
