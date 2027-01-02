# Audit log (AUD-02, 03, 06)

App `audit` (`web/src/apps/audit`); the history of one thing is also shown inside other apps. Core: `internal/modules/aud`. No worker and no operation of the privileged helper.

## State
| Feature | State | Missing |
|---|---|---|
| AUD-02 Search and filter | complete | – |
| AUD-03 History of one thing | complete | only containers offer earlier identities and names (`history.container`); other modules can offer the same |
| AUD-06 Keeping time and privacy | complete | – (the lowest time is 30 days; a policy that demands more comes with SET-09 in 1.x and offers `audit.minimum`) |

## Actions
| Action | Right | What |
|---|---|---|
| `audit.list`, `.get`, `.choices` | `audit.read` | filters by person, area, result, risk, kind, thing, address, elevation and time; `actions` holds the actions whose sentence contains the text |
| `audit.filters`, `.filters.save`, `.filters.remove` | `audit.read` | up to 50 for each person; sharing needs the right for the whole server; a text that looks like a secret is refused |
| `audit.history` | signed in | `{kind, id, show: changes\|all, before}`; who may see the thing sees its history; what others were refused is left out |
| `audit.rules`, `.rules.set` | `audit.manage` | keeping time from 30 to 3,650 days, and network addresses `full`, `shortened` after 30 days, or `none`; a time below a policy is refused (`AUD-06-E1`) |
| `audit.mine`, `audit.about` | signed in | everything that is stored about oneself; `audit.about` for others needs `audit.read` |

Settings: `aud.keep-entries`, `aud.addresses-of-people`. A shorter keeping time is told to everybody with `audit.manage`, whichever page it came from.

## Between modules
| Name | Form | Direction |
|---|---|---|
| `history.<kind>` | `aud.Knower` | used: earlier identities, names and the day of creation; offered by CTR |
| `history.events` | `aud.Happenings` | used: what happened without an action in NOVA; offered by MON |
| `audit.minimum` | `aud.Minimum` | used once policies exist (SET-09, 1.x) |

## Records of Core
`aud_filter`, `aud_fact`, besides the audit log itself. Shortening an address does not break the chain of the entries.
