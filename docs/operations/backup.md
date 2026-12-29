# Backup

This is about NOVA's own records: people, settings, history, audit log and keys. It does **not** contain your projects and databases.

There is no command for this in the Alpha stage. This way was tried:

```sh
sudo systemctl stop nova-core.socket nova-core nova-web nova-preview   # terminals run on
sudo tar -C / -czf /root/nova-$(date +%F).tar.gz etc/nova var/lib/nova
sudo systemctl start nova-core.socket nova-core nova-web nova-preview
sudo chmod 600 /root/nova-*.tar.gz
```

**The archive contains `keys/master.key`, which opens all stored secrets.** Encrypt the archive before it leaves the server, and keep it apart from other backups.

NOVA also copies its records before every update, to `/var/lib/nova/updater`. That helps against a bad version, not against a broken disk.

## Restoring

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
