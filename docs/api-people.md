# People, roles and permissions: actions and interfaces

Module `internal/modules/prm`, app `web/src/apps/people` (title "People"). Design: `decisions/people.md`. Linking a Linux account (`prm.accounts.list`, `prm.account.link`): `api-iam.md`.
"own" = any signed-in person. "fresh" = the kernel answers `IDENTITY` without a fresh check. Confirm with the name of the person unless something else is written.

## Types

```ts
type Scope = { kind: 'everything'|'project'|'environment'|'folder'|'container'|'database'|'service', id?: string, env?: string, name?: string }
type Access = {            // one grant
  id: string, role?: Role, permission?: string,        // exactly one of the two
  scope: Scope, except: Scope[],
  since: string, until?: string, remind: 'remind'|'offer',
  by: string, reason?: string, raised?: boolean,       // raised: bound to one browser
  review?: 'no-projects'|'guest',                      // the update to scopes could not limit it; only for people who manage people
  empty?: boolean,                                     // the scope contains nothing at present (PRM-05-E2)
  endedAt?: string, endedBy?: string, endedWhy?: 'removed'|'replaced'|'expired'|'handover' }
// environment: id is the one of the application, env its environment. As an exception, project '*' stands for every project.
type Role = 'Owner'|'Administrator'|'Developer'|'Operator'|'Viewer'|'Guest'
type Person = { id, name, login, state: 'active'|'suspended', account, roles: Role[], fullControl: string[], strong: boolean, seenAt,
  access: Access[], self: boolean, may: boolean,       // may: I may change this person (not myself, nobody above me)
  onlyOwner: boolean, endsAt?: string }                // endsAt: when the last right ends
type Invitation = { id, name, email?, by, role: Role, scope: Scope, except: Scope[], accessUntil?, account: {how: 'new'|'existing'|'none', name?},
  createdAt, until, openedAt?, state: 'open'|'expired'|'withdrawn'|'declined'|'accepted', person?: string }
type Decision = { allowed: boolean, rule: Rule, permission: string, allows: string,   // allows: the sentence of the permission
  access?: Access, place?: {kind, id?, name?, project?, projectName?},               // names outside the asker's view are left out
  person: {id, name}, fullControl: boolean, terminal: boolean,                       // terminal && fullControl: roles do not limit this person
  givers: string[],                                                                  // people who can give it
  linux?: {path, owner, group, mode, needs: 'read'|'write'|'enter', ok: boolean} }
type Rule = 'signed-in'|'grant'|'raised'|'own'|'no-grant'|'outside'|'except'|'ended'|'whole'|'state'|'unknown'|'console'|'unreadable'
```

## People and access

| Action | Permission, class | Input → answer |
|---|---|---|
| `prm.people.list` | `people.manage`, View | → `Person[]` |
| `prm.person.get` | own, View | `{person?}` → `{person: Person, history: Access[], sessions: number}`; without `person` or with one's own id for everybody, others need `people.manage` |
| `prm.roles.list` | own, View | → `[{name: Role, people: number, permissions: [{name, allows, risky}], whole: boolean, needsEnd: boolean, mayGive: boolean, why?: 'above'\|'owner'}]`; `whole`: always the whole server |
| `prm.scopes.list` | `people.manage`, View | `{kind, search?}` → `[{scope: Scope, includes: [{kind, count}], projectName?}]`; `includes` says what comes with a project, kinds `application`, `container`, `database`, `domain`, `secret`, `service` |
| `prm.access.look` | `people.manage`, View | `{person?, role?\|permission?, scope, except?, until?, replaces?}` → `{gains: Permission[], loses: Permission[], empty: boolean, outside?: string, fullControl: boolean, terminal: boolean}` with `Permission = {name, allows, risky}`; `outside`: name of something just outside the scope |
| `prm.access.give` | PRM-03, Critical | `{person, name, role?\|permission?, scope, except?, until?, remind?, reason?, replaces?: accessId}` → `Access` |
| `prm.access.end` | PRM-03, Critical | `{person, name, access, reason?}` → `{}` |
| `prm.access.scope` | PRM-05, Change | `{person, name, access, scope, except?}` → `{access: Access, before: {scope, except}}`; never to `everything` |
| `prm.access.until` | PRM-06, Change | `{person, name, access, until?: string, remind?}` → `{access: Access, before: {until?, remind}}`; no `until`: no end |
| `prm.access.keep` | PRM-05, Change | `{person, name, access}` → `{}`; takes the sign `review` away |
| `prm.account.groups` | PRM-02, Critical | `{person, name, groups: string[]}` → `{groups: string[], fullControl: string[]}`; the further groups of the Linux account, which `prm.accounts.list` names in `groups`; `PRM-NO-ACCOUNT` |

Refusals: `PRM-03-E1` last Owner, `PRM-03-E2` above one's own, `PRM-05-E1`, `PRM-05-E2` only as `empty`, `PRM-06-E1` (`data.suggested`), `PRM-SELF` (nobody changes their own rights), `PRM-OWNER-HANDOVER` (Owner is given with `prm.ownership.offer`), `PRM-WIDER` (the whole server is only given as a new right).
Role Guest covers one project, nothing else (`PRM-GUEST-SCOPE`, also refused by the database); more is given in addition as a single right. Without an end it gets seven days. A right never lasts longer than the one of its giver.

## Invitations

| Action | Permission, class | Input → answer |
|---|---|---|
| `prm.invites.list` | `people.manage`, View | → `{invitations: Invitation[], tunnel: boolean, mail: boolean, standard: {role, hours}}`; `tunnel`: the server is reachable only by tunnel (PRM-01-E3) |
| `prm.invite.make` | PRM-01, Critical | `{name, email?, role, scope, except?, accessUntil?, account: {how, name?}, hours: 1..336}` → `{invitation: Invitation, token: string, extended: boolean, tunnel: boolean}`; the token is answered once and never stored. Link: `<origin>/#/invite/<token>` |
| `prm.invite.again` | PRM-01, Critical | `{id, name, hours?}` → as `make`; the earlier link stops |
| `prm.invite.withdraw` | PRM-01, Change | `{id, name}` → `Invitation` |

Refusals: `PRM-01-E2` (`data.suggested`), `PRM-02-E1…E3`, `PRM-INVITES-FULL` (50 open), `PRM-INVITE-OVER` (`again` and `withdraw` of one that was answered).

Before the sign-in (over HTTP, like the claim):

| Action | Input → answer |
|---|---|
| `prm.invite.open` | `{token}` → `{by, serverName, name, login, role, scope, projectName?, permissions: [{name, allows}], accessUntil?, until, account: {how, name?}, passkeys: boolean, shortest: number}`; tells the inviter that the link was opened |
| `prm.invite.passkey` | `{token, name, login}` → `{flow, passkey}` |
| `prm.invite.app` | `{token, name, login}` → `AppSetup` |
| `prm.invite.accept` | `{token, name, login}` + `{flow, passkey, password?}` or `{password, app, appCode}` → `{recoveryCodes, account, password: boolean}` + cookie |
| `prm.invite.decline` | `{token}` → `{}`: "this is not for me" |

Refusals: `PRM-01-E1` (expired, withdrawn, used or unknown: one answer for all), `PRM-INVITE-VOID` (the inviter may no longer give this), `PRM-LOGIN-TAKEN`, `INS-UNSAFE`.

## Requests (PRM-07)

`Request = {id, person: {id, name}, permission, allows, object: {kind, id?, name?, project?, projectName?, env?}, hours: number, reason, action?, back?, at, state: 'open'|'granted'|'declined'|'expired'|'withdrawn', answeredBy?, answeredAt?, note?, mine: boolean, mayAnswer: boolean, strong: boolean, wider: Role[], until?, covers?: Scope}`; `hours` 0: permanently. `object.kind` is empty for the whole server, otherwise `project`, `app`, `file`, `container`, `database`, `service`, `secret`, `address` and other kinds that a module locates. `covers` (while open): what a yes gives without a `scope`. It is wider than the object if the right cannot be held for one thing.

| Action | Permission, class | Input → answer |
|---|---|---|
| `prm.requests.list` | own, View | → `{requests: Request[], approvers: number}`; one's own and those that one can answer |
| `prm.request.make` | own, Change | `{permission, object?: {kind, id, env?}, hours: 0..720, reason, action?, back?}` → `Request`; `PRM-07-E1` as `data` of a created one is never an error: `approvers: 0` in the list says it; `PRM-07-E2` (`data.request`), `PRM-REQUESTS-FULL` (ten open), `PRM-REQUESTS-OFF` |
| `prm.request.remind` | own, Change | `{id}` → `Request`; once an hour (`PRM-REMINDED`) |
| `prm.request.withdraw` | own, Change | `{id}` → `Request` |
| `prm.request.answer` | `people.manage`, Change | `{id, decision: 'grant'\|'decline', hours?, scope?, note?}` → `Request`; `grant` only for what was asked for or less, with an end, and if `strong` is false; otherwise `PRM-NEEDS-CONFIRMATION` |
| `prm.request.grant` | `people.manage`, Critical | `{id, name, hours?, scope?, note?}` → `Request`; also for rights that only administrators have, without an end, or wider than asked for |

A refusal `NO-PERMISSION` carries `data: {permission, action, object?}`: exactly what `prm.request.make` and `prm.why` take.

Other refusals: `PRM-HAVE-ALREADY`, `PRM-REQUEST-OVER` (answered already), `PRM-IS-SUSPENDED`. A request ends after 14 days, or when the project, application, address, secret or database that it is about is gone.

## Raised rights (PRM-08)

| Action | Permission, class | Input → answer |
|---|---|---|
| `prm.raise.get` | own, View | → `{entitled, strong, longest: minutes, reasonNeeded, raised?: {id, since, until, reason}}` |
| `prm.raise.start` | `access.elevate`, Critical, confirm `administrator rights` | `{minutes: 5..120, reason}` → `{id, since, until, reason}`; `PRM-08-E1`, `PRM-RAISE-WEAK` (needs a strong sign-in) |
| `prm.raise.end` | own, Change | → `{}` |

`me.get` has `raised?: {id, since, until, reason}` and `endsAt?` (when the person's last right ends).

## Suspend, remove, return (PRM-09)

| Action | Class | Input → answer |
|---|---|---|
| `prm.leave.look` | View | `{person}` → `{sessions, access: number, projects: [{id, name, account}], apps: [{id, name}], plans: [{id, name}], secrets: [{id, name, project}], programs: [{id, start, name, project?}], account, fullControl: string[], others: Person-lite[] ({id, name})}` |
| `prm.person.suspend` | Critical | `{person, name, reason?, programs?: 'leave'\|'stop'}` → `{ended, locked: boolean, stopped, left: [{name}]}` |
| `prm.person.back` | Critical | `{person, name}` → `Person`; `PRM-NO-ACCESS-LEFT` if all rights have ended meanwhile |
| `prm.person.remove` | Critical | `{person, name, to?: personId, programs: 'leave'\|'stop'}` → `{handedOver: [{kind, name}], ended, locked, stopped, left: [{name}], secrets: number}`; `PRM-09-E1` if there is work to hand over and no `to` |

## Why (PRM-10)

| Action | Input → answer |
|---|---|
| `prm.why` (own, View) | `{person?, permission, object?: {kind, id, env?}, path?}` → `Decision`; others only with `people.manage`. `path` also asks Linux |

## Ownership (PRM-13)

`Offer = {id, from: {id, name}, to: {id, name}, how: 'add'|'replace', role?: 'Administrator'|'Viewer'|'', at, until, state: 'open'|'accepted'|'declined'|'withdrawn'|'expired', toMe: boolean, fromMe: boolean}`

| Action | Permission, class | Input → answer |
|---|---|---|
| `prm.ownership.get` | own, View | → `{owners: [{id, name}], offers: Offer[], notIncluded: ('cloud'\|'domain'\|'code'\|'backup-key'\|'ssh')[]}` |
| `prm.ownership.offer` | `server.ownership`, Critical | `{person, name, how, role?}` → `Offer`; `PRM-13-E2`, `PRM-13-WEAK` (the present Owner), `PRM-IS-OWNER`, `PRM-OFFER-OPEN` |
| `prm.ownership.accept` | own, Critical, confirm the name of the server | `{id, server}` → `Offer`; `PRM-13-E1`, `PRM-OFFER-VOID` |
| `prm.ownership.decline`, `.withdraw` | own, Change | `{id}` → `Offer` |

## Events

`person.invited {role, scope, until}`, `person.joined {person, account}`, `person.role-changed {person, before, after, scope, change: given|ended|scope|until|suspended|back}` (also to the person), `person.removed {person, handedOver, ended}`,
`grant.expired {person, role, scope}`, `access.requested {permission, object, hours}`, `access.answered {decision, by}` (also to the person), `access.elevated {person, minutes, reason}`, `server.ownership-changed {before, after, how}`.

## For modules of Core

- `c.May(permission, core.Object)`, `c.MayIn(permission, projectID)`, `c.MayAll(permission)`; `c.Can(permission)` only says "at least somewhere". `c.MayAt` is `May` for an object whose project the caller already knows, `c.Sees(object)` is for lists.
- `c.While(permission, object)` in a stream: it ends as soon as this right ends, also if the person keeps the right elsewhere.
- `k.Decide(person, permission, object) Decision{Allowed, Rule, Grant, Place}`, `k.Everywhere(person, permission)`.
- `k.Locate(kind, fn)`: a module names the project of its objects, from kind and ID only. What a browser says about names and projects is not used.
- `k.Works(core.Work)`: a module names work that is handed over when a person is removed.
- `prm/reach.go` holds one line for each action. `at(…)`: the named fields of the input decide before the action runs. `itself()`: the action asks with `c.May` or filters. `own()`: only things of the person who asks. `server()`: needs the right on the whole server. An action without a line is closed for everybody whose right does not cover the whole server.
- `internal/modules/reach_test.go` fails if a new action has no line (`TestPRM05_EveryActionHasALine`), if a field that can name an object is not covered (`TestPRM05_EveryField`), and if a person with every right on project A reaches project B (`TestPRM05_T02_EveryAction`).
- What a person cannot see is answered with NOT-FOUND, as if it did not exist. Actions with `server()` answer NO-PERMISSION before they look.
