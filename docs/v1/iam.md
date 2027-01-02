# Sign-in: lock screen, sessions, access tokens, new devices, new address, emergency (IAM-07, 08, 12, 15, 16, 17)

Page: Account. Reasons: `docs/decisions/programs.md` (tokens and companion), `docs/decisions/connection.md` (new address).

## State
| Feature | State | What is missing |
|---|---|---|
| IAM-07 Lock the screen | complete | – |
| IAM-08 Limit how long a session lives | complete | – |
| IAM-12 Create an access token | complete | A rotation with an overlap of old and new does not exist: the old secret stops at once. |
| IAM-15 Tell people about a new device | complete | Messages outside of NOVA need a channel of ALR. |
| IAM-16 Move passkeys to a new address | complete | – |
| IAM-17 Sign everyone out at once | complete | It pauses what modules register with `Pauses`; others go on. |

"Complete" means: built on the server and in the interface and covered by tests here. Trials on an installed package: `web/e2e-real/access.spec.ts`, not yet run.

## Actions
| Action | Who | Note |
|---|---|---|
| `iam.lock`, `iam.lock.get`, `iam.unlock`, `iam.active` | own session | work while the screen is locked; nothing else does |
| `iam.lock.options`, `iam.lock.never`, `iam.display.start` | own session | `never` for one browser; a display shows things and never gets its rights back |
| `iam.limits.get`, `.look`, `.set` | `access.policy` | `look` says whom a change would sign out |
| `iam.tokens.choices`, `.check`, `.list` | `tokens.manage`, own list for everybody | the secret is in none of them |
| `iam.tokens.create`, `.replace` | `tokens.manage`, Critical, fresh | the only answers with a secret, once |
| `iam.tokens.revoke` | own; of others with `people.manage` | ends everything that the token has made |
| `iam.tokens.release` | own (`limits`), `access.emergency` (`emergency`) | |
| `iam.companion.begin`, `.take` | public | see `docs/v1/api.md` |
| `iam.companion.look`, `.allow`, `.refuse` | everybody, in the browser only | `may: look` gives only the rights under which nothing can be changed. A right such as `audit.read`, which also covers an action of a higher risk, is left out |
| `iam.devices.list`, `.mine`, `.other`, `.forget` | own | `other` ends the session and blocks the way in that was used |
| `iam.move.get`, `.invite`, `.mine` | `people.manage`; own | links work once, for one day |
| `iam.move.look`, `.begin`, `.finish` | public, with the link | |
| `iam.emergency.get`, `.start`, `.release`, `.release-all`, `.end` | `access.emergency` | only an Owner ends it |

## Tokens: what always holds
- A token is `nova_<24>_<43>`. The records have a slow, salted hash of the secret; a fast fingerprint exists in memory only, after one correct use. The secret is never in a record, a message, an error or the log of the front door.
- Each request uses the rights of the token *and* of the person at this moment. A person without a right has no token with it, whatever the token was made for.
- The database itself ends all tokens when a person is suspended or removed, and refuses every change that would widen or lengthen one.
- Revoking and replacing end the tokens that were made with it, in the same step. Open connections are closed at once.
- A token that makes a token gives it neither more rights nor more time.
- Going back to an earlier version of NOVA does not bring withdrawn tokens, sessions, rights, passwords or passkeys back: `internal/updater/carry.go`.

## Records
`iam_token`, `iam_token_network` (networks that were seen), `iam_clock`, `iam_emergency`, `iam_paused`, `iam_place`, `iam_news`, `iam_move`, `iam_move_link`. Waiting companions are in memory only.

Events: `token.created`, `token.revoked`, `token.released`, `session.new-device`, `session.ended`, `access.policy-changed`, `access.emergency-started`. No helper operation.
