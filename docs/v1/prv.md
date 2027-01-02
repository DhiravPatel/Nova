# Shared previews and warnings about open ports (PRV-03, PRV-08)

The private preview of Alpha is described in `docs/decisions/preview-origin.md`; why shared ones are built this way: `docs/decisions/shared-previews.md`.

## State
| Feature | State | Missing |
|---|---|---|
| PRV-03 Share a preview | complete | members see the list in Previews; a picker of single members belongs to COL |
| PRV-08 Warn about open ports | partly | closing by itself works with a consent that is kept in SEC (`security.consent.*`). The safety timer also counts for it: the door stays closed only if somebody confirms within its time, otherwise it opens again and is only reported for 24 hours. Decision needed whether such a closing may stay. UDP is not looked at |

On an installed package: not tested, see `web/e2e-real/sharing.spec.ts`.

## Actions
| Action | Feature | Right | Input | Note |
|---|---|---|---|---|
| `previews.name.get` | PRV-03 | `previews.share` | – | public name, whether it is ready, its problem |
| `previews.name.set` | PRV-04 | `server.connection`, critical | `name`, empty takes it away | an address of Domains; never a name of NOVA, nor one above or below it |
| `previews.share.look` | PRV-03 | `previews.share` | `port` | own sign-in, insides of a development server, database in use, what is left of the limits |
| `previews.share` | PRV-03 | `previews.share`, critical | `port`, `audience` (`members`, `link`), `minutes`, `may` (`use`, `look`), `password`, `path`, `name` | the link is given once; `PRV-03-E1` without a name that is ready |
| `previews.share.extend` | PRV-03 | as above, Disrupt | `id`, `port`, `minutes` | counted from now |
| `previews.share.end` | PRV-03 | as above | `id` | at once; no identity check, because it only takes away |
| `previews.shares` | PRV-03 | `previews.share` | – | own ones, those of projects with the right, or all |
| `previews.shared`, `previews.share.pass` | PRV-03 | signed in | `id` | for members; the address works once, for 30 seconds |
| `ports.exposed` | PRV-08 | `ports.read` | – | programs that the internet reaches; `unsure` if only the provider's firewall could stop it (`PRV-08-E1`) |
| `ports.expected.set` | PRV-08 | `security.firewall` | `port`, `on`, `reason` | counts for this program at this port |

Recorded without a person: `previews.share.ended` with the reason (`time`, `program`, `other`, `right`), the port and the visits.

Settings: `prv.longest-shared-preview` (15 minutes to 7 days, start 24 hours), `prv.warn-about-open-ports`.

Limits: 20 shares; 25 browsers for each; ten minutes without the program end a share.

## Between Core, gate and Front Door
`prv.share.host` (stream: the name), `prv.share.enter`, `prv.share.check`. Socket of the gate: `/run/nova-gate/share.sock`, only for the account of the Front Door. Pages of the gate lie below `/.nova-share/`, because the web servers keep `/.nova-gate/` for themselves.

## Records
`prv_share` (digests of link and password only; ended rows go after seven days), `prv_expected`, the key `name` in `prv_state`. Visitors are in memory: after a restart of Core they open the link again.

Events: `preview.shared` (port, audience, until), `port.exposed` (reach, program if the person may know it).

## Between modules
| Name | Form | Direction |
|---|---|---|
| `dom` → `OwnNames`, `OwnOpen`, `OwnSee`, `OwnClose` | methods | used |
| `ins` → `OwnHosts()` | method, new file `internal/modules/ins/hosts.go` | used: names that foreign code must not get |
| `iam` → `Live`, `Digest`, `Guess` | methods | used |
| `sec.doors`, `cld` | as in `docs/v1/sec.md` | used: what the internet reaches |
| `prv` → `Shared()` | method | used by SEC: the Security Center lists everything that is shared now |
| `prv` → `Expected(port)` | method | used by SEC, which does not warn about such a port |
| `sec.closer` | interface, `internal/modules/sec/consent.go` | used: closes a new door if the consent was given |
| ALR rule `door-open-to-the-internet` | source | PRV adds only kinds that SEC does not report |
