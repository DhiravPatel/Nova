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
Root tests run in their own network and mount namespaces (`internal/helper/alone`) with a copy of `/etc` and a read-only `/`. They refuse to start if they are not separated from the real server.

`test/linux/safety.sh` tries the safety timer on a whole system: a container with systemd, without a network to the outside, and a visitor in a namespace inside. The code of the helper makes the change and kills itself. Then no program of NOVA is left. Proven there: systemd takes a closed door, an opened one (ufw) and the settings of SSH back after a minute; they are back as well when the machine is cut off (`SIGKILL`) and started while the change waits; nothing can be confirmed without a new sign-in; a confirmed change is still there after a cut; the files of ufw and SSH are the same as before.

## The score (SEC-01)
The list in its order is the result; the number is a summary. An open critical point costs 30 and holds the score at 40 or below, a high one 12 (75), a medium one 5 (95), a small one 2 (99). More of the same kind add little, so ten old packages do not hide one open database. A check that could not run never counts as good: its former findings stay, the score is at most 99, and with half of the checks missing there is no number at all. "Outside" is part of the score only for servers that are reached from the internet. Exceptions need a reason, an end and `security.harden`, because they change what everybody sees.

## Sign-ins (SEC-07)
The helper reads the system's records every two minutes. Marks say what is new for this account: a new network (/24, /48), a new key, a first use, a first time as root, an unusual hour (only with 20 earlier visits, and it wakes nobody). Nothing from before the first reading is marked. Equal sign-ins within 70 minutes of a day are one line, so a machine that comes every minute hides nothing. Failures are kept as numbers.

The helper leaves a small entry in the records every ten minutes. If one is missing later, there is a gap. An intruder with root could forge these entries; the gap finds the careless ones, and the page does not promise more.

Only the person concerned can answer "was that you?". For sessions of NOVA the sign-in asks itself (IAM-15), so here they are only marked.

## Weaknesses (SEC-08)
Comparing version numbers raises false alarms, because distributions correct without a new number. NOVA takes the system's own list of updates first, and the notices of the distribution at osv.dev only after a person has agreed, because names and versions of packages leave the server for it. Findings never do. Kernels are judged by updates and the restart that is due, since several are installed side by side. What nobody can correct yet is not called urgent, unless it is being attacked.

## Exposed secrets (SEC-10)
The search runs with the rights of one account, never as root: the person's own, and weekly those of the owners of projects. Whether a file is in the web is asked at the web server of this machine and not guessed. Only files that everybody on the internet can fetch, that no page needs, and that belong to the searching account are closed without a question; the former rights are kept. Everything else waits for a button. Values are never stored, only the kind, the place and the line.

## Accounts (SEC-12)
NOVA locks accounts and takes them out of groups. It does not write rules of sudo and does not change shells of services: chapter 3.5 has no action for it, and the page shows the commands. Accounts that PRM has locked are opened only there. Nobody is called unused before 90 days of records.

## The cloud identity (SEC-17)
One table in the kernel refuses connections to 169.254.169.254 for everybody except root, `nova-sender` and the chosen accounts. It has no safety timer, because it touches outgoing connections to this one address and can lock nobody out. The containers are one choice, since an address inside does not prove which container asks. Not stopped: a container that runs as root in the network of the server, and the short time between the start of the machine and of Core. "Everyone" blocks nothing and only notes who asks. Accounts that used it are named before they lose it.
