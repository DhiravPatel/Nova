# The firewall is read from the kernel, narrowed in a table of its own, and every change can return

## Reading
ufw, firewalld, nftables and Docker all end in the same tables of the kernel. NOVA reads those and calculates for each door who gets in, over both address families. It does not believe the settings of one tool. This is also the only way to show truthfully that a published port of Docker passes ufw. A rule that NOVA does not understand makes the answer "unknown", never "closed".

## Writing
NOVA's own rules live in the table `inet nova_firewall`. Its chain runs in `prerouting` at priority -150, before the engine changes the target of a packet, so one place closes doors of programs and of containers. Foreign rules stay untouched.

Such a table can only narrow: what it accepts can still be dropped by a later chain. To open a door past ufw or firewalld, NOVA therefore adds a rule in the way of that tool, remembers it, and removes only what it added. With other foreign tables that close a door, NOVA refuses and explains.

`nova-firewall.service` loads the table at the start and after every change. It works without Core and without the helper.

## Nobody is locked out
- A plan is calculated first for the addresses of open SSH connections and for the address from which the person uses NOVA. If one would be shut out, the change is refused; the page offers an exception.
- The change waits for a confirmation from a **new** connection. The safety timer belongs to systemd (`services-and-safety-timer.md`), so the old state returns also when Core is dead or the server starts anew.
- A door with an end remembers what counted before. More time never makes the exception the normal state.
- An earlier state can be brought back later. That is a change like any other, with the same checks.

## SSH
NOVA writes one file, `00-nova.conf`, because the first value counts in sshd. The result is read from `sshd -T` and not from the files. Passwords are refused only if an account with full control is proven to get in with a key. Accounts without a key are named before.

Keys of others: NOVA never rewrites lines it did not write. It refuses such a key through `RevokedKeys`, which counts for every account and every file at once.

## Attackers
Blocks are entries with an end in a set of the kernel, so they expire without NOVA. Never blocked: private networks, the server itself, open SSH connections, addresses from which people signed in during the last 30 days, and the exceptions of people. Above 100 attacking networks single blocks do not help; new SSH connections of strangers are then slowed down for 15 minutes. If fail2ban or CrowdSec is there, NOVA shows it and leaves its blocks alone.

## Looking from outside
A test from the server itself would prove nothing, and a service of the maker does not exist. So NOVA makes a command for another own computer. It only connects, and its answer carries a mark that is valid once and for two hours.

## Tests
Root tests run in their own network and mount namespaces (`unshare -mn`) with a read-only `/`. They refuse to start if they are not separated from the real server.
