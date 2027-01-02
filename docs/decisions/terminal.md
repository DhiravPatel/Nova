# An elevated shell is a unit of systemd that the person's own sudo starts

The feature says "by the Privileged Helper, as one named action", but the closed list of chapter 3.5 names no action for a shell, and such an
action would be root for everything. So the worker runs `sudo -k -- systemd-run --pty --unit=nova-raised-…` as the account of the person. NOVA
adds no way to root that the account does not have. An account without sudo gets no elevated shell, and the page says what to ask for.

The time limit holds without NOVA: `RuntimeMaxSec` ends the unit 130 minutes after its start at the latest.

**The first process of the unit is a small `/bin/sh` that only waits for the shell.** When the line is lost (the right is withdrawn, the session ends,
the keeper is killed), the kernel sends a hang-up to the first process, and with its end systemd ends everything else in the unit, after ten seconds by
force. Before, the shell of the person was the first process, and `trap '' HUP` in it was enough to keep root after the right was gone. Found by
`TestTRM09_T01_RealRoot` on Linux.

Who is root can of course start something outside of the unit. Against that only the record helps, and the recording where it is on.

# Output that is shared is covered by Core, not by the browser

A share is a copy. Values of the secret store and what looks like a secret are covered before it is sealed, and the person sees the result first.

# What a colleague wrote is shown before it runs

A profile of somebody else, and every profile that starts with a snippet, runs only after its present content was seen (`TRM-13-LOOK`). The print that
was seen is kept for each person, so every change asks again.
