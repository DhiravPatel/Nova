# Security Center: firewall, look from outside, SSH, keys, attackers (SEC-02 to SEC-06)

App `security`, sections `firewall`, `outside`, `ssh`, `keys`, `blocks` (`web/src/apps/security/sections.ts`; a new section is one line there, its file and its texts). `openApp('security', { section: 'firewall', port, proto })` opens the question for one door.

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
| `security.outside.get` | `security.read` | reads |
| `security.outside.begin`, `.finish` | `security.scan` | reads |
| `security.ssh.get` | `security.read` | reads |
| `security.ssh.plan` / `.set` | `security.ssh` | reads / critical, safety timer |
| `security.keys.list` | `security.read` | reads |
| `security.keys.add`, `.remove`, `.back` | `security.keys` | critical |
| `security.keys.fetch`, `.owner` | `security.keys` | reads, change |
| `security.blocks.list` | `security.read` | reads |
| `security.blocks.add`, `.release`, `.never`, `.watch` | `security.block` | change, with an undo |

There are no streams. Pages ask again after an event.

Events: `firewall.changed`, `ssh.settings-changed`, `ssh.key-changed`, `attacker.blocked`, `exposure.found`, `protection.reverted`. Alerts: `door-open-to-the-internet`, `sustained-attack-on-the-sign-in`.

Settings: `sec.block-after` (10 failures in ten minutes, 3 to 50), `sec.length-of-a-block` (60 minutes, doubles when repeated, at most 30 days). The waiting time of the safety timer is `svc.time-to-confirm-vital-changes`.

## Records of Core
`sec_change` (every change with the state before and after), `sec_key` (who owns a key), `sec_gone` (removed keys that can come back), `sec_use`, `sec_block`, `sec_spared` (who would have been blocked and was not, with the reason), `sec_never`, `sec_state`.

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

The worker operation `sec.host-keys` fetches the public keys of a user of GitHub, GitLab or Codeberg.

## For other modules
Is a door open, and open or close it:

```go
if d, ok := core.Use[sec.Doors](k, "sec.doors"); ok {
	r, err := d.Reach(ctx, "tcp", 5432) // r.World: yes, no, unknown; r.Container: past ufw
	a, err := d.Set(c, sec.DoorIn{Proto: "tcp", Port: 5432, Who: "private"})
}
```

`Set` needs `security.firewall`, and the calling action must itself be critical with a fresh identity. A button that only leads here uses `openApp` above.

Keys of a person, for somebody who leaves: `core.Use[*sec.Module](k, "sec")` with `KeysOf(ctx, person)` and `RemoveKey(c, in)`.

Checks for the security score (SEC-01): `AddCheck(Check{Name, Feature, Run})` during registration, `Checks(ctx)` runs all. `Known: false` means "could not look" and must never count as good. There are `door-open`, `firewall-basis`, `firewall-unread`, `outside`, `ssh` (findings `ssh-passwords`, `ssh-root`, `ssh-root-key`, `ssh-methods`), and checks of keys and blocks (findings `key-of-removed-person`, `key-without-owner`, `key-weak`, `blocks-off`).

## Limits
- SEC-03: a person runs a command on another own computer, or follows instructions for a phone. A public checking point and linked servers do not exist, so there is no test by button and `sec.outside-check` is not defined.
- SEC-02: the firewall of a provider is only explained, not read (CLD). UDP programs that listen are not listed. The old kind of iptables rules is read, but was tried only with recorded answers.
- SEC-05: a key that somebody else wrote is refused on the whole server, its line stays in the file.
- SEC-06: SSH and NOVA's own sign-in are watched, not the sign-in pages of applications.
- After NOVA is removed its own table lasts until the next restart; the removal says so.
