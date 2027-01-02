# Cloud provider link (CLD-01, CLD-03, CLD-10)

App `cloud`, tabs `machine`, `firewall`, `rescue`. `openApp('cloud', { tab: 'firewall', port, proto })` opens the question for one door. Decisions: `docs/decisions/cloud.md`.

## State
| Feature | State | Missing |
|---|---|---|
| CLD-01 Recognise the machine | complete | prices, traffic and the credit for bursts need more rights and belong to later features |
| CLD-03 The provider's firewall | partly | can be read and changed at Hetzner, DigitalOcean and AWS (security groups); Google and Azure are recognised and get instructions. Network ACLs of AWS are named, not changed. The check from outside after a change is a button that leads to SEC-03 |
| CLD-10 A way in for emergencies | complete | – (Services shows it before a restart, T08, to people with `cloud.read`) |

No real provider was asked so far, only stand-ins with recorded forms of answers.

## Actions
| Action | Right | Risk |
|---|---|---|
| `cloud.get`, `cloud.again` | `cloud.read` | reads |
| `cloud.link.get` | `cloud.read` | reads, without secrets |
| `cloud.link.set` | `cloud.link` | by the catalogue; takes the access data once |
| `cloud.link.remove` | `cloud.link` | change, fresh identity |
| `cloud.firewall.get`, `.plan` | `cloud.firewall` | reads |
| `cloud.firewall.set`, `.own`, `.back` | `cloud.firewall` | critical |
| `cloud.firewall.confirm`, `.take-back` | `cloud.firewall` | change |
| `cloud.rescue.get` | `cloud.read` | reads |
| `cloud.rescue.tried` | `server.settings` | change |

NOVA itself records `cloud.firewall.returned` when a change returns or ends. No streams. Event: `cloud.firewall-changed`. Setting: `cld.ask-the-machine-s-description` (on).

## Records
`cld_state` (the last description, without start-up data), `cld_link` (provider, region, number of the server, and the **name** of the entry in Secrets), `cld_change` (rules before and after), `cld_tried`. The access data lie only in Secrets.

## Operations of the sender (`internal/modules/cld/cloud`)
`cloud.self`, `cloud.wall`, `cloud.wall.change`, `cloud.wall.own`, `cloud.identity.newer`. The privileged helper is not used.

## Outside addresses
| Address | When |
|---|---|
| `http://169.254.169.254` | at the start, when the description is a day old, and by button; only if the hardware names a known provider and the setting is on |
| `https://api.hetzner.cloud/v1` | only with a link |
| `https://api.digitalocean.com/v2` | only with a link |
| `https://ec2.<region>.amazonaws.com/` (`.com.cn` for China) | only with a link |

All of it in the role **sender**. Core has no network. Redirections are not followed, and the client for the providers refuses this machine, private networks and the description address.

## For other modules
```go
if x, ok := core.Use[interface{ Reach(ctx context.Context, proto string, port int) string }](k, "cld"); ok {
	x.Reach(ctx, "tcp", 443) // everyone, list, nobody; unknown without a link
}
```
`cld.machine` gives MON the kind and limits. SEC-17 uses `Self()` and `Newer(c)`. INS names the firewall of the provider as the cause of a closed port only if it was really seen.
