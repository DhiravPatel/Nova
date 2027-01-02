# Domains: actions

Module `internal/modules/dom`, app `web/src/apps/domains` (id `domains`, module DOM). Reasons: `decisions/domains.md`. Types marked `entrance.X`, `api.X`, `names.X` are in `internal/entrance`, `internal/helper/entrance/api`, `internal/names`. "job" means that the answer is a job. Lists are never null. **Every action that asks for a confirmation also takes `name`**, the main name of the address (`Address.name`), beside `id`; it has to be the same text as `confirm.object`. The kernel compares both before the action runs. If Go and this file differ, correct this file.

## Shapes

`Target = {kind: release|app|container|port|folder|redirect|closed|last, app?, env?, project?, service?, container?, port?, folder?, whole?, to?, permanent?, title?, text?}`. `release` is an environment of an application (`app` + `env`, see Releases below); `closed` and `last` are what a deleted application leaves, and nobody can choose them. `app` is a program of a project (`project` + `service`, its reserved port); `container` is a name + the port inside; `port` is on this server.
`Seen = {label, address?, state: answers|silent|unknown, project?, projectName?, sideDoor?: {address, port, why}, notice?: empty|maintenance|missing|last|closed, pass?: boolean}`: how the server sees a target now. `notice` means that visitors get an answer of NOVA itself: nothing is live yet, maintenance, the environment no longer exists, the last word of a deleted application, or 410. With `pass`, people who are signed in to NOVA and may see the project get the application meanwhile, after `https://<address>/.nova-gate/start?to=/`.
`why` of a side door: `program` (it listens on all addresses) or `container` (its port is published on all addresses). `Route = {id, path, strip, target: Target, seen: Seen, weight: number, more: [{target: Target, weight, seen: Seen}]}`: with `more` (at most 9) the visitors are spread over all targets by weight (1 to 100). In inputs `weight` (1) and `more` ([]) may be left out; in answers `more` is never null. Spread targets are of kind app, container or port, and none is there twice; anything else is `INVALID` with data `route`. `DOM-02-E1` names the one that does not answer. One that falls silent later keeps its place and shows it in its own `seen`. `Redirect = entrance.Redirect`.

`Address = {id, name, shown, names[], toMain, project, projectName, state: waiting|preparing|works|failing|off, problem?: Fault, target: string, routes: Route[], redirects: number, certificate?: Certificate, protection: {kind: none|password|people, roles[], people[], open[], passName, tokens}, record, notice: none|resting|maintenance, traffic?: {requests, failed, series[24]}, file?, kind?, at, by}`. `file` is set if the address was taken over from a present web server (`kind`) and can be given back. `name` is ASCII, `shown` readable. `waiting`: the DNS record is not right yet; NOVA goes on by itself.
`Certificate = {id, names[], authority, method: web, start, end, state: requested|valid|due|failing|expired|replaced, next?, attempts, problem?: Fault, own: boolean, former?: {id, end}}`.
`Entrance = {kind?, name, version, role: watch|add|replace, running, installed, can[], broken?: api.Broken, elsewhere?: {what, where}}`.
`Dns = {state: right|wrong|spreading|missing|shield|unknown, self: names.Self, records: [{type: A|AAAA, name, value, is[], state: right|wrong|missing|extra}], look: names.Look, readyAt?, provider?: {name, help}, problem?: Fault, at}`.

## Overview and entrance (DOM-10)

| Action | Permission | Input → answer |
|---|---|---|
| `domains.overview` | read | → `{addresses: Address[], entrance: Entrance, servers: api.Server[], holders: api.Holder[], offers[], self: names.Self, projects[{id,name}], limits, adopted}` |
| `domains.find` | read | reads the present web servers anew → `{servers, holders, offers, adopted}`; `adopted[{kind, file, line, project, projectName}]` are sites taken over under Getting started, only those whose project the person may see. A web server in a container and Traefik also come here: role `watch`, each site with `special` (its label), so they are only looked at. Needs the right on the whole server, because it shows the sites of everybody |
| `domains.entrance.install` | adopt, Critical, `confirm.object` = "Web server" | `{kind}` → job |
| `domains.entrance.role` | adopt, Critical, same object | `{kind, role: watch\|add}` → `{entrance}`; `watch` is refused while NOVA has addresses there |
| `domains.entrance.compare` | adopt, View | `{kind, file}` → `{before: entrance.FoundSite[], after: Address[]}`: what taking over would do. An action of its own, because the kernel asks for the confirmation of a critical one before it runs |
| `domains.entrance.adopt` | adopt, Critical, object = the main name | `{kind, file, names[] (all names of the file, the main one of its first site first)}` → job. All addresses of a file go together |
| `domains.entrance.return` | adopt, Critical, object = the main name | `{address (id), name}` → job: gives it back with its original file, together with all others of that file |

## Addresses (DOM-01, DOM-02, DOM-06)

| Action | Permission | Input → answer |
|---|---|---|
| `domains.get` | read | `{id}` → `{address, dns?: Dns, redirects: Redirect[] (first 500), more, versions[]}` |
| `domains.targets` | read | `{}` → `{releases[{app, env, name, label, style, live, project, projectName, suggest?}] (empty without DEP), apps[{project, projectName, service, port, running, suggest? (a name to start with)}], containers[{name, ports[], project?}], ports[{port, program, project?}], folders[]}` |
| `domains.check` | manage | `{name, www?: boolean (look at the other form too), project?}` → `{name, shown, www: boolean (the name is a domain by itself, so people also try it with www), dns: Dns, used?: {by: address\|found, target, id?, file?}, suggestions[]}`; asks the name servers |
| `domains.connect` | manage | `{name, www: none\|both\|redirect, main?: name\|www, target: Target, project?, move?}` → `{address}`; goes on by itself (`waiting` → `preparing` → `works`) |
| `domains.dns` | read | `{id}` → `Dns`, asks again, at most every 15 s for each name |
| `domains.disconnect`, `domains.disconnect.back` | manage | `{id}` → `{}` |
| `domains.routes.look` | manage | `{id, routes: Route[], redirects?: Redirect[] (instead of the stored ones), url?}` → `{order[] (ids), problems[{code, message, ids[]}], answer?: {rule, kind, target, passed: {url, fields{}}}}` |
| `domains.routes.set` | manage, Disrupt, object = name | `{id, name, routes[], anyway?}` → `{address, tookMs}` |
| `domains.redirects.set` | manage, Disrupt, object = name | `{id, name, add[], remove[] (from), all?: Redirect[], token?}` → `{count, chains}` |
| `domains.redirects.find` | read | `{id, text?, after?, limit?}` → `{redirects[], total}` |
| `domains.redirects.read` | manage, upload | a table (CSV or lines "from to") with input `{id}` → `{redirects: count, problems[{line, text}], loops[], sample[], token}`; `domains.redirects.set` with `{id, name, token}` replaces all with it; the token lives 30 minutes |
| `domains.versions` | read | `{id}` → `{versions[{version, at, by, what}]}` |
| `domains.versions.back` | manage, Disrupt, object = name | `{id, name, version}` → `{address}`. A version holds routes and redirects; protection and names stay as they are. What it leads to is checked like a new choice |
| `domains.notice.set` | manage, Disrupt, object = name | `{id, name, notice: none\|maintenance, text?}` → `{address}` |

Faults: `DOM-01-E1` to `E3`, `DOM-02-E1` (data `project`), `DOM-02-E2` (data `routes[], wins`), `DOM-06-E1` (data `from[]`), `DOM-NO-ENTRANCE` (nothing receives visitors yet), `DOM-GONE` (the web server whose sites were taken over was removed by hand; its former files are kept), `DOM-NAME`, `DOM-USED` (data as `used`; with `by: found` the way is `domains.entrance.adopt`, `move` only moves between addresses of NOVA), `DOM-OWN` (a target of NOVA itself), `DOM-UNHEALTHY` (the web server was not well, so the former state is back; `detail` is its answer).

## Certificates (DOM-03)

| Action | Permission | Input → answer |
|---|---|---|
| `domains.certificate.renew` | manage | `{id}` → job |
| `domains.certificate.back` | manage | `{id}` → `{address}`: the former one, while it is valid |
| `domains.authority.get` / `.set` | read / manage | `{authority: default\|own, directory?, root?, keyId?, keyMac? (empty: the present one stays), contact}`; secrets are never returned |

## Protection (DOM-08)

| Action | Permission | Input → answer |
|---|---|---|
| `domains.protection.look` | manage | `{id, kind}` → `{ownSignIn, sideDoors[{address, port, why}], hints[], home, tunnel: boolean, able: boolean}`. `hints`: `own-sign-in` (DOM-08-E1), `side-door`, `tunnel` (only people with the tunnel can pass), `not-encrypted` (DOM-08-E2), `no-gate` (this web server cannot ask) |
| `domains.protection.set` | manage, Critical, object = name | `{id, name, kind: none\|password\|people, password? (empty: the present one stays), roles[], people[], open[], passName}` → `{address}` |
| `domains.protection.tokens` | manage | `{id}` → `{tokens[{id, name, at, by, lastUsed, until}]}` |
| `domains.protection.token.make` | manage, fresh | `{id, name, days}` → `{token}` once; sent as `Nova-Gate-Token` |
| `domains.protection.token.end` | manage | `{id, token}` |
| `domains.gate.pass` | SignedIn | `{site, to}` → `{url}`: checks role and person; the browser goes there. Page of the interface: `/gate/<site>?to=<path>` |

## Traffic (DOM-12)

`domains.traffic {id, period: hour|day|week|month|quarter}` (read) → `{from, step (milliseconds), points[{at, people, robots, failed, bytes, p50, p95}], total{requests, people, robots, visitors, failed, bytes, p50, p95}, pages[], slow[], missing[], origins[], releases[{at, name}], shield, visitors: full|shortened|none}`. Different visitors are only known for each minute, so for longer steps and in `total` the number is that of the busiest minute; `DOM-12-E1` if recording is off. `domains.record.set {id, on}` (manage).

## Releases (DEP)

DEP offers `dom.Releases` as `"dep"`; without it nothing here changes. On `*dom.Module`:

```go
Lead(c *core.Ctx, app, env string, s Served) error
AddressesOf(app, env string) []Of                              // env "": any of the application
Numbers(ctx context.Context, app, env string, port int, from, to time.Time) (Numbers, error)
NoPass(c *core.Ctx, app, env string) []string                  // addresses at which ServedNotice.People has no effect
Farewell(c *core.Ctx, app string, remove bool, last Served) (names []string, err error)
```

- **`Served`**: at most one of `Ways`, `Folder`, `To`, `Closed`; `Notice` goes with none, `Ways` or `Folder`. None at all shows "Nothing here yet". An environment that `ServedBy` does not know shows "Not available". `To` is checked like the target of a redirect, but has to be a full address without a name and password, and may not lead back to the same address (`DOM-06-E1`). The path that somebody asked for is dropped; a query stays.
- **`Lead`** is one exchange. It returns when the web server proved the new state, and with nginx when ten looks in a row show it, because its former processes accept for a moment longer. An error means that visitors are where they were (`DOM-02-E1` nobody listens on a port, `DOM-UNHEALTHY`, `DOM-FOLDER`). Without an address it returns at once.
- **`Farewell`** with `remove` disconnects the addresses that lead only to the application (`domains.disconnect.back` works) and takes its routes out of the others. Without, names and certificates stay, and `last` (`Notice`, `To`, `Closed`, or nothing for a plain notice) goes into the records of DOM.
- **`Numbers`** counts whole minutes, about ten seconds late, for two days. `port` is one way of a trial. 0 is everything that no other route of the address has answered; then a minute that had begun before `from` is left out. Errors are 5xx of the application, not notices. `DOM-12-E1` if nobody counts: recording is off, or the web server is Apache.

A route to a release stands alone (`more` is refused). Whoever may not see the project gets the target without `app` and `env`, and gives it back like that.

**Messages of a code host.** Addresses with a route to a release pass `POST /.well-known/nova-hook/<id>` to the gate, also behind protection or a notice. 204 before Core is asked, 404 for other methods, 413 above 1 MB, 429 with `Retry-After` (60 in a burst and 5 a second for each visitor, 30 and 1 for each id).

## Folders beside a present Caddy

A Caddy that was here before NOVA follows links, also to private keys. The helper lets it show only folders into which nobody but root can put a link (`DOM-FOLDER-OPEN` otherwise, with `path`, `where`, `why`). Core looks every two minutes; a folder that became open is closed, and `seen.shut` of its target holds `{where, why}` (writable, link, large, disk, missing) until it is corrected. `servers[].open` lists folders `{folder, where, why}` that the own sites of such a Caddy show although others can write there; the interface warns of them before NOVA joins.
