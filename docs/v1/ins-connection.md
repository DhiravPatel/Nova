# The connection (INS-06, INS-08, INS-09, INS-10)

Page: Getting started, Connection. Reasons: `docs/decisions/connection.md`.

## State
| Feature | State | What is missing |
|---|---|---|
| INS-06 Choose how the browser reaches the server | partly | The cloud session tunnel needs CLD. The server's own firewall is looked at here and opened in the Security Center. |
| INS-08 Own domain | partly | A client certificate as an extra gate is not built; allowed addresses are. |
| INS-09 Bare IP address | partly | Whether the address is reserved at a provider is asked, not looked up (CLD). |
| INS-10 Private network | complete | – |

Nobody is locked out: the SSH tunnel to `127.0.0.1:8443` is no entry in the list of ways and cannot be closed from NOVA. `nova doctor` prints the command for it, and `nova recover` lets root on the server make a new way to sign in. Trials: `web/e2e-real/connection.spec.ts` and `address.spec.ts`, not yet run.

## Actions
All need `server.connection` on the whole server.

| Action | Risk | What it does |
|---|---|---|
| `ins.reach.get` | View | present way, the one that opens, earlier ones, networks, people who have to register |
| `ins.reach.check` | View | looks at the requirements of a plan and changes nothing |
| `ins.reach.begin` | Critical, fresh | requests the certificate; typed: the name, `public`, the card, or `without my address` |
| `ins.reach.try` | Change | opens the new way for two minutes |
| `ins.reach.confirm` | Change | only from the new address |
| `ins.reach.stop` | Change | gives it up |
| `ins.reach.close` | Critical, fresh | closes an earlier address that was kept |
| `ins.reach.tunnel` | Critical, fresh | closes everything except the tunnel at once |
| `ins.reach.restore` | Critical, fresh | an earlier way again, with the same checks and trial, for 30 days |
| `ins.reach.remind` | Change | asks people without a passkey or an app to add one |

States: `preparing` → `ready` → `trying` → `active` → (`kept` →) `closed`, or `failed`. The records allow one active way and one that opens.

## For other modules
- `core.Use[func() bool](k, "ins.public")`: an address can be reached from the internet.
- `core.Use[func(context.Context) error](k, "ins.tunnel-only")`: closes every other way.
- Events `connection.changed` (old and new profile) and `connection.published` (address, end of the certificate).
- Front Door: the stream `internal.ins.ways` (`internal/web/ways`). Each part only gets its own kind.
- Domains: `OwnOpen`, `OwnSee`, `OwnClose` and others in `internal/modules/dom/own.go`.
- Names: `names.cards` lists the network cards, because Core cannot see them.

## Errors
| Code | When |
|---|---|
| INS-06-E1 | not confirmed; `cause` and `rule` (INS-06-E2) if no browser came |
| INS-06-E3 | the list leaves the person out; `you` has the addresses |
| INS-08-E1, E2 | while it waits, with `value` and `is`, or `again` |
| INS-08-E3 | `people` |
| INS-08-E4 | `holders` |
| INS-09-E1 | `provider`; the person can say that the address is reserved |
| INS-09-E2 | the alert about the certificate, sent by Domains after the second failure |
| INS-09-E3 | the authority did not reach port 80 |
| INS-10-E1, E2 | at the card, and at the active way |

## Certificates in a private network
- From the network: Tailscale only, over its own interface on the server. Its settings have to allow the account `nova-core` (`TS_PERMIT_CERT_UID`).
- Own authority: valid for ten years, certificates for 90 days, renewed 30 days before the end.
- Self-made: 397 days, because browsers accept no longer ones. People trust it again after that.

## Not built
See `docs/INTEGRATION.md`.
