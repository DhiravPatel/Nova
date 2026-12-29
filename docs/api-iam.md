# Sign-in, claim, people (IAM, INS, PRM)

Written from the code; `internal/modules/{iam,ins,prm}`. "public" = before the sign-in, "own" = any signed-in person,
"console" = only root through `nova …` on the server. "fresh" = the kernel answers `IDENTITY` without a fresh check.
Actions before the sign-in go over HTTP, because only HTTP can set the cookie. So do `iam.signOut` and `iam.sessions.end`.

## For people who build other parts: sign in without anything

```sh
NOVA_PORT=8451 NOVA_PREVIEW_PORT=8452 tools/slot go run -tags novadev ./cmd/nova dev /tmp/nv-xyz
curl -c jar -H 'Origin: http://localhost:8451' -H 'X-Nova: 1' -X POST -d '{"input":{}}' localhost:8451/api/v1/wish/iam.dev-sign-in
```

With the tag `novadev`, `ins.hello` says `"dev": true`, the sign-in page has a button "Sign in for development", and the identity check
has a button that confirms without proof (`iam.dev-confirm {action}`). Without the tag these actions do not exist (a test proves it).

## Before the sign-in

| Action | Input | Answer |
|---|---|---|
| `ins.hello` (`GET /api/v1/hello`) | – | `{version, claimed, signedIn, serverName, label, mode: "tunnel"\|"public", reset, safe, passkeys, dev?}` — `reset`: root has started a recovery and a code waits; `safe`: secrets may be typed here; `passkeys`: the address is a name |
| `ins.claim.info` | – | `{serverName, hostKeys: [{kind, fingerprint}], codeWaits}`; `INS-05-E3` once there is an owner |
| `ins.claim.begin` | `{code}` | `{kind: "claim"\|"reset", accounts: Account[], account, name, login, passkeys, shortest, keepsPerson}` |
| `ins.claim.passkey` | `{code, name, login}` | `{flow, passkey: PublicKeyCredentialCreationOptionsJSON}` |
| `ins.claim.app` | `{code, name, login}` | `AppSetup = {id, secret, uri, picture: ["0110…"], expiresAt}` |
| `ins.claim.finish` | `{code, name, login, account}` + `{flow, passkey, password?}` or `{password, app, appCode}` | `{recoveryCodes, fullControl: string[], password: bool}` + cookie |
| `iam.passkey.challenge` | – | `PublicKeyCredentialRequestOptionsJSON`, valid two minutes |
| `iam.passkey.sign-in` | `{passkey, stay}` | `SignIn` + cookie |
| `iam.password.sign-in` | `{login, password, stay}` | `SignIn` |
| `iam.second-factor` | `{ticket, kind: "app"\|"recovery", code, stay}` | `SignIn` + cookie |

`SignIn = {done, need?: "second-factor", ticket?, methods?: ("app"|"recovery")[], must?: "password", recoveryLeft?}`

Refusals: `INS-05-E1…E4`, `INS-CODE-WRONG` (`data.left`), `INS-UNSAFE`, `IAM-01-E1…E3`, `IAM-02-E1…E3`, `IAM-WAIT` and `IAM-09-E1` (429,
`data.retryAfterMs`), `IAM-START-AGAIN` (ticket too old), `IAM-SECOND-FACTOR`, `IAM-UNSAFE`, `IAM-BUSY` (503), `IAM-NO-PASSKEYS`.

## Signed in

| Action | Feature, class | Input → answer |
|---|---|---|
| `me.get` | View | → contract, plus `must: "password"` (nothing else is permitted until the password is changed) and `recovery: {left, saved}` |
| `iam.confirm.options` | View | `{action}` → `{methods: ("passkey"\|"code"\|"password")[], passkey?, minutes}`; `IAM-05-E2` without a strong method |
| `iam.confirm` | View | `{action, passkey \| code \| password, once?}` → `{confirmedUntil}`; `IAM-05-E1` (`data.left`), `IAM-05-E3` after three wrong ones: the session is locked |
| `iam.account.get` | View | → `{person: {id, name, login, account, fullControl[]}, passkeys: [{id, name, host, here, blocked, createdAt, usedAt}], apps: [{id, name, createdAt, usedAt}], password: {set, changedAt, shortest}, recovery: {left, saved}, passkeysPossible, onlyOwner}` |
| `iam.passkey.begin` | Change, fresh | → `{flow, passkey: creation options}` |
| `iam.passkey.finish` | Change, fresh | `{flow, name, passkey}` → `{name}` |
| `iam.passkey.rename` / `.remove` | Change / Change, fresh | `{id, name}` / `{id}` → `{name}` |
| `iam.app.begin` / `.finish` / `.remove` | Change, fresh (finish: own secret) | `{name}` → `AppSetup` / `{id, code}` → `{name}` (`IAM-03-E1`, `data.clockOffsetSeconds?`) / `{id}` → `{name}` |
| `iam.recovery.create` | Change, fresh | → `{codes: string[10]}`, earlier ones stop at once |
| `iam.recovery.saved` | Change | `{code}` (one of the new ones, not used up) → `{left, saved}` |
| `iam.password.set` | Change, fresh | `{password, repeat, endOthers?: true}` → `{ended}`; `IAM-11-E1`, `IAM-11-E2` |
| `iam.password.remove` | Change, fresh | → `{}`; only with a passkey |
| `iam.sessions.list` | View | `{person?}` → `[{id, device, method, ip, mode, startedAt, seenAt, endsAt, current, locked}]` |
| `iam.sessions.end` | Disrupt | `{what: "one"\|"others"\|"all", id?, name?, person?, reason?}` → `{ended}`; confirm with `name`, `"all other sessions"` or `"all sessions"` |
| `iam.signOut` | Change | → `{}`, removes the cookie |
| `iam.blocks.list` / `.remove` | `access.policy` | → `[{network, at, until, accounts, failures}]` / `{network}` |
| `ins.connection.get` | View | → `{mode, address, addresses[], hostName, sshPort, port, account, hostKeys[]}` |
| `ins.doctor.run` | View | `{address?}` → `{links: [{id, state: "ok"\|"warn"\|"broken"\|"unknown", finding, data}], first, broken}` |
| `ins.welcome.get` / `.set` | own | → `{choice: ""\|"sample"\|"repository"\|"look", done: ("create"\|"open"\|"change"\|"see"\|"next")[], project, hidden, team}` / any of `choice, done, project, hidden` |
| `prm.people.list` | `people.manage` | → `[{id, name, login, state, account, roles[], fullControl[], strong, seenAt}]` |
| `prm.accounts.list` | `people.manage` | → `Account[] = [{name, fullName, home, shell, fullControl[], usedBy}]`, without root and system accounts |
| `prm.account.link` | Critical | `{person, name, account}` → `{account, previous, fullControl[]}`; `PRM-02-E1…E3`; confirm with the person's name |

`fullControl` lists reasons: `uid`, `group:docker`, `sudo`, `sudo-without-password`, `owns:/etc/cron.d`, `unknown`. Empty: no known way to root.

## Console

| Command | Action |
|---|---|
| `nova claim-code` | `ins.claim-code {account, address, sshPort}` → `{code, expiresAt, server, kind}` |
| `nova recover [--person X] [--ownership] [--keep-sessions] [--reason T] [--server NAME]` | `iam.recover` → the same and `{person, affected[]}` |
| `nova status` | `ins.status` → `{server, version, state, codeUntil, owners[]}` |
| `nova doctor [--ssh-port N]` | runs by itself, also when NOVA does not |

More commands: a file in `internal/ctl` with `func init() { add("word", Command{Help, Run}) }`.

## For modules of Core

- `core.Use[*iam.Module](k, "iam")`: `Person`, `People`, `Owners`, `EndAll(ctx, person, reason, by)`, `Server(meta)`. `iam.Public(meta)`, `iam.Safe(meta)`.
- `core.Use[*prm.Module](k, "prm")`: `Check(c, account)`, `List`.
- The SET module provides the look of the server: `k.Provide("server.look", func() core.Data)` with `name, label, colour, production, lowMemory`.
  Until then the host name is shown.
- `internal/seal`: `seal.Load(k.Dirs.MasterKey(), "scr.value")` → `box.Seal(value, rowID, column)` / `box.Open(...)`; bound to purpose and place.
- Events: `session.started` `{person, name, method, device, mode, ip}`, `session.ended` `{person, reason, by}`, `session.refused` `{reason, method, ip, mode, failures}`,
  `signin.attack-detected` `{pattern: "one-account"|"one-network", accounts, networks, until?}`, `identity.confirmed` `{for, class, method}`,
  `identity.factor-changed` `{factor: "passkey"|"app"|"recovery"|"password", name, change: "added"|"removed"|"blocked"}`, `identity.recovery-used` `{left, ip, mode}`,
  `identity.password-changed` `{ended}`, `identity.reset` `{people, reason, origin, by}`, `server.claimed`, `person.account-linked` `{person, account, previous, fullControl}`.
  Seen by `people.manage` (IAM, PRM) and `server.settings` (INS), IAM events also by the person concerned.
- Settings beyond the catalogue: `iam.block-time` (minutes), `iam.never-block` (list of networks).

## What "Getting started" expects of other applications

It hides nothing and imitates nothing: a step whose application is missing says so and can be skipped.

- `projects`: opens with `{create: true, template: "static"}` or `{import: true}`; Core emits `project.created` with the project as object.
- `files` and `previews`: open with `{project: id}`. `backups`: opens with `{create: true}`.
- Objects of the kind `project` can be opened with `openObject`.

## Tests

- Go: `tools/slot go test ./internal/modules/iam ./internal/modules/ins ./internal/modules/prm` (also with `-tags novadev`). `internal/modules/iam/iamtest` has a browser with cookies and a software passkey for other modules.
- Real accounts, sudo rules and systemd: `tools/vm testroot ./internal/helper/session/`.
- Real browser with a virtual passkey against a real NOVA: build `nova` and `nova-dev` (`-tags novadev`) into one folder after `npm run build`, then in `web/`: `NOVA_BIN=/that/folder ../tools/slot npx playwright test -c playwright.real.config.ts`.
