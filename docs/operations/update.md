# Update

## In the desktop

*Updates* shows the version, what a new one brings, notices about holes, and the way back. **Update to …** asks once and then works by itself.

## On the console

```sh
sudo nova update --check            # only look
sudo nova update                    # install what is offered
sudo nova update --version 0.2.0    # an exact version from the signed list
sudo nova update --status           # the last update
```

`--watch 2` to `60` sets the minutes of watching (5 from the start). `--list FILE` takes a signed list from a file, for servers without internet; the packages must then be reachable on a mirror, set as `{"repository":"https://mirror.example/nova"}` in `/etc/nova/update.json`.

## What happens

1. The list of versions is checked: signature, date, and that it is not older than one seen before.
2. The new package is fetched, and the present one too for the way back. Both must have the checksums of the signed list.
3. The new version tries to read a *copy* of the records. If it cannot, nothing is changed.
4. The package is exchanged and the parts restart. In our tests the interface was away for one to two seconds. Terminals, containers and databases keep running.
5. The new version is watched. If it does not answer or stops, the old version and the records from before the exchange return by themselves.

The state is on the disk before every step. After a power cut the next start goes back or carries on, before NOVA answers.

## When updates install themselves

In the settings, *Install new versions of NOVA*: `tell me`, `security by itself` (from the start) or `everything in the window`. NOVA sends only its version and channel when it asks.

## Notices about holes

A separate signed list. A server says whether it is concerned, and by default closes a function with a critical hole until the correction is installed (setting *Critical holes*). You can open it again under *Updates*; this is written to the audit log.

## With apt or dnf

`sudo apt upgrade` works too. The records are copied to `/var/lib/nova/updater/before-VERSION` first, and shells keep running. But apt and dnf do not watch the new version, so **it does not return by itself**. Prefer the ways above.
