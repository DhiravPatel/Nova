# Security Center (SEC-01 to SEC-08, SEC-10, SEC-12, SEC-17)

App `security`, sections `score` (opens first), `firewall`, `outside`, `ssh`, `keys`, `blocks`, `signins`, `accounts`, `weaknesses`, `secrets`, `identity` (`web/src/apps/security/sections.ts`; a new section is one line there, its file and its texts). `openApp('security', { section: 'firewall', port, proto })` opens the question for one door.

## State
| Feature | State | Missing |
|---|---|---|
| SEC-02 Firewall | complete | UDP programs that listen are not listed, but their doors can be set by number |
| SEC-03 Look from outside | partly | only "another own computer" with a command, or a phone; no public checking point, no linked servers (FLT), no run by button |
| SEC-04 Harden SSH | complete | – |
| SEC-05 SSH keys | complete | – |
| SEC-01 Security score | complete | no weekly summary (no module sends one); the list before a release reads it (`sec.critical`), PRJ-13 is not built |
| SEC-07 Sign-ins | complete | sign-ins at the console are read only where the system notes them by PAM |
| SEC-08 Known weaknesses | partly | software inside of containers is not examined (CTR-15 is a later release); kernels and other systems than Debian and Ubuntu are judged only by the system's own list of updates |
| SEC-10 Exposed secrets | partly | a path is blocked at the proxy only for addresses that NOVA serves, and only exactly this path; other websites need their own settings. Values from the secret store are looked for only in folders of their project |
| SEC-12 Accounts and administrator rights | partly | lock and take out of groups, with a way back; rules of sudo and shells of services are only explained, because the closed list of chapter 3.5 has no action for them |
| SEC-17 Cloud identity | complete | containers that use the network of the server as root are not stopped |
| SEC-06 Block attackers | partly | SSH and the sign-in of NOVA are watched; the sign-in pages of applications are not, and blocks do not reach visitors behind another proxy (DOM) |

Safety timer: `docs/decisions/services-and-safety-timer.md`; the trial on a whole system is `test/linux/safety.sh`.

## Actions
Everything counts for the whole server. Owners and Administrators have these rights from the start. "Critical" means: name typed, identity fresh, and a second approver if the policy asks for one; the kernel does this from the catalogue.

| Action | Right | Risk |
|---|---|---|
| `security.changes` | `security.read` | reads |
| `security.confirm`, `security.take-back` (`id`) | the right of the change itself | change |
| `security.history` (`kind`: `firewall`, `ssh`) | `security.read` | reads |
| `security.firewall.get` | `security.read` | reads |
| `security.firewall.plan`, `.basis-plan` | `security.firewall` | reads: says what a change would do |
| `security.firewall.set`, `.basis`, `.restore` | `security.firewall` | critical, safety timer |
| `security.consent.get` | `security.read` | reads: whether new doors are closed by themselves, and what PRV shares now |
| `security.consent.give` / `.withdraw` | `security.firewall` | critical / change; can be withdrawn without a fresh identity |
| `security.outside.get` | `security.read` | reads |
| `security.outside.begin`, `.finish` | `security.scan` | reads |
| `security.ssh.get` | `security.read` | reads |
| `security.ssh.plan` / `.set` | `security.ssh` | reads / critical, safety timer |
| `security.keys.list` | `security.read` | reads |
| `security.keys.add`, `.remove`, `.back` | `security.keys` | critical |
| `security.keys.fetch`, `.owner` | `security.keys` | reads, change |
| `security.blocks.list` | `security.read` | reads |
| `security.blocks.add`, `.release`, `.never`, `.watch` | `security.block` | change, with an undo |
| `security.score.get` / `.check` (a job) | `security.read` | reads / change |
| `security.score.aside`, `.aside-off` (`key`, `until`, `reason`) | `security.harden` | change |
| `security.signins.list` (`show`, `period`, `person`) | `security.read` | reads; recorded if it shows others |
| `security.signins.ask` | `security.read` | change |
| `security.signins.mine`, `.other` | signed in, only the person concerned | change |
| `security.accounts.list` | `security.accounts` | reads |
| `security.accounts.lock`, `.group-remove`, `.back` | `security.accounts` | critical |
| `security.weak.get` / `.check` (a job), `.settings`, `.aside`, `.aside-off` | `security.scan` | reads / change |
| `security.secrets.get` / `.scan` (a job), `.close`, `.back`, `.harmless`, `.harmless-off` | `security.scan` | reads / change |
| `security.secrets.block`, `.unblock` | `security.scan` and `domains.manage` | change; `SEC-NOT-OUR-ADDRESS` if NOVA does not serve it |
| `security.identity.get` | `security.read` | reads |
| `security.identity.set`, `.newer` | `security.harden` | critical |

There are no streams. Pages ask again after an event.

Events: `firewall.changed`, `ssh.settings-changed`, `ssh.key-changed`, `attacker.blocked`, `exposure.found`, `protection.reverted`, `security.score-changed`, `login.unusual`, `weakness.urgent`, `secret.exposed`, `account.changed`. Alerts: `door-open-to-the-internet`, `sustained-attack-on-the-sign-in`.

Settings: `sec.check-level` (personal, public, strict; without a choice it follows the connection mode), `sec.block-after` (10 failures in ten minutes, 3 to 50), `sec.length-of-a-block` (60 minutes, doubles when repeated, at most 30 days). The waiting time of the safety timer is `svc.time-to-confirm-vital-changes`.

## Records of Core
`sec_change` (every change with the state before and after), `sec_key` (who owns a key), `sec_gone` (removed keys that can come back), `sec_use`, `sec_block`, `sec_spared` (who would have been blocked and was not, with the reason), `sec_never`, `sec_state`, `sec_account` (locks and groups that can come back), `sec_asker` (who used the cloud identity), `sec_visit`, `sec_tried` (failures as numbers), `sec_beat` and `sec_gap` (missing records), `sec_weak` (details of weaknesses, without what is installed), `sec_aside` (exceptions with reason and end), `sec_find` (places of secrets, never values), `sec_score`, `sec_consent` (who agreed that new doors are closed, and when).

## Operations of the privileged helper (`internal/helper/sec`)
| Operation | Does |
|---|---|
| `sec.firewall.read`, `.plan` | reads the rules of the kernel and calculates who reaches each door |
| `sec.firewall.set` | changes NOVA's own table, and the rules NOVA itself made in ufw or firewalld; safety timer |
| `sec.firewall.tidy` | ends doors whose time is over, loads NOVA's table again if somebody emptied it |
| `sec.ssh.read`, `.plan` | asks `sshd -T` and reads who came in with what |
| `sec.ssh.set` | writes `/etc/ssh/sshd_config.d/00-nova.conf`, tested with `sshd -t`; safety timer |
| `sec.keys.list`, `.add`, `.drop`, `.refuse` | keys of accounts; changes only NOVA's own lines and the list `/etc/ssh/nova_refused_keys` |
| `sec.block` | table `inet nova_block`, each origin with its end |
| `sec.attempts` | failed sign-ins from the system's records |
| `sec.signins.read`, `.gaps` | successful sign-ins and raised rights; whether records exist for times in which the helper wrote one |
| `sec.accounts.read` | accounts, groups, age of passwords (never a digest) and the rules of sudo |
| `sec.identity.read`, `.set` | table `inet nova_identity`: who may connect to 169.254.169.254; no other address |

Locks and groups use the operations of PRM (`prm.lock`, `prm.groups`).

## Operations elsewhere
Role **sender** (`internal/modules/sec/weak`): `weak.match`, `weak.details`, `weak.attacks`. Session worker, with the rights of one account: `sec.scan` (finds secrets that others can read, and asks the web server of this machine on 127.0.0.1 whether it hands the file out), `sec.scan.rights` (changes the rights of one file of this account).

The worker operation `sec.host-keys` fetches the public keys of a user of GitHub, GitLab or Codeberg.

## Outside addresses
| Address | Role | When | What is sent |
|---|---|---|---|
| `https://api.osv.dev/v1/querybatch`, `/v1/vulns/<id>` | sender | daily and by button, only after the switch in Weaknesses | names and versions of the system's source packages, the name of the system |
| `https://www.cisa.gov/sites/default/files/feeds/known_exploited_vulnerabilities.json` | sender | the same | nothing |

Findings are never sent (SEC-R3). The addresses of the cloud are in `cld.md`.

## For other modules
What is attacked now (PKG): `core.Use[func(context.Context) map[string]bool](k, "sec.attacked")`, the exact form is in `weaknesses.go`. Critical open points for a readiness list: `core.Use[func(context.Context) (int, bool)](k, "sec.critical")`; false means "nobody knows". The whole result: `Summary(ctx)` of `*sec.Module`.

Is a door open, and open or close it:

```go
if d, ok := core.Use[sec.Doors](k, "sec.doors"); ok {
	r, err := d.Reach(ctx, "tcp", 5432) // r.World: yes, no, unknown; r.Container: past ufw
	a, err := d.Set(c, sec.DoorIn{Proto: "tcp", Port: 5432, Who: "private"})
}
```

`Set` needs `security.firewall`, and the calling action must itself be critical with a fresh identity. A button that only leads here uses `openApp` above.

Close a new door without a person (PRV-08): `core.Use[sec.Closer](k, "sec.closer")`; it does nothing without the consent. SEC itself uses `prv` (`Expected`, `Shared`) and `dom.paths` (`Block`, `Unblock`, `Blocked`).

Keys of a person, for somebody who leaves: `core.Use[*sec.Module](k, "sec")` with `KeysOf(ctx, person)` and `RemoveKey(c, in)`.

Checks for the security score (SEC-01): `AddCheck(Check{Name, Feature, Run})` during registration, `Checks(ctx)` runs all. `Known: false` means "could not look" and must never count as good. A new finding needs its `title`, `why` and `next` under `point.` in `web/src/apps/security/en.json` and its name in `center.test.tsx`; a new check its name under `check.`.

## Limits
- SEC-03: a person runs a command on another own computer, or follows instructions for a phone. A public checking point and linked servers do not exist, so there is no test by button and `sec.outside-check` is not defined.
- SEC-02: the firewall of a provider is in the app Cloud (`cld.md`). UDP programs that listen are not listed. The old kind of iptables rules is read, but was tried only with recorded answers.
- SEC-05: a key that somebody else wrote is refused on the whole server, its line stays in the file.
- SEC-06: SSH and NOVA's own sign-in are watched, not the sign-in pages of applications.
- After NOVA is removed its own table lasts until the next restart; the removal says so.
