# Services are read by Core and changed by the helper; systemd keeps the safety timer

## Reading

Core reads services through the system bus. That needs only a unix socket, which its unit allows (`RestrictAddressFamilies=AF_UNIX`),
and no rights: systemd shows this to every account. The helper would have to stay awake for it and would grow. Signals are
followed only while somebody watches; otherwise Core looks every ten seconds for failures.

## Changing

Only the helper changes services, over `/run/systemd/private`, so no other program's rules (polkit) take part. The operations
are `start`, `stop`, `restart` and `reload` of one *existing* `.service`; the name is resolved by systemd first, so an alias is judged as
its target. The helper judges protection itself and does not believe Core. Protected are units by name, by function (its place on the message
bus, the files it starts, the programs running in it, and what else would stop with it) and by the Owner's own choice.

Known settings (`sshd -t`, `nginx -t`, …) are tested before a restart. This happens in a short-lived unit `nova-check-*`, because such programs open
sockets and the helper has no network.

## The safety timer (`internal/helper/safety`)

Chapter 3.12 places the timer in the helper. The helper ends after 30 seconds without work, and could itself be what broke, so the
*clock* is a timer of systemd (`nova-safety.timer`) that calls `nova safety-return`. The record lies on disk, synced, before the change begins.
While a change waits, `/etc/systemd/system/nova-safety-boot.service` exists too and restores the state during a start of the machine,
before network and SSH. If either cannot be prepared, nothing is changed.

Confirming needs a proof: a login session (SSH or console) that systemd-logind registered **after** the change. An existing connection
proves nothing, because it survives a broken SSH server. `sudo nova confirm` works without the browser, `--undo` returns at once.

Returning is a closed list of steps: put a file back, have a unit run (again). How other modules use it stands at the top of
`internal/helper/safety/safety.go`. A restart has no older settings to put back: its return means "have the service running".
