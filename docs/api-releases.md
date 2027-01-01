# Releases: actions and interfaces

Module `internal/modules/dep`, app `web/src/apps/releases` (title "Deployment Center"). Design: `decisions/releases.md`. Messages between the parts: `internal/release/release.go`.
All types that are not written out here (Plan, Step, Check, Choice, CommitInfo, Change, Checked, Usage) are those of that file, as JSON. "job" as in the other files.

## Applications and environments

| Action | Permission | Input → answer |
|---|---|---|
| `apps.list`, `apps.watch` (stream) | `apps.read` | → `{apps: App[]}` |
| `apps.get` | `apps.read` | `{app}` → App |
| `apps.look` | `apps.manage`, View | `{project, dir?}` → `{look: Look, engine: boolean, room: Room, variables: Need[], names: string[]}`: suggestions; changes nothing |
| `apps.create` | `apps.manage` | `{project, name, plan, checks[], health?, env: {name, label?, colour?}, database?, test?}` → App |
| `apps.try` | `apps.manage` | `{app}` → job → `{run}`: trial build and start, never published |
| `apps.ready` | `apps.read` | `{app, env}` → `{points: Point[]}`: readiness list |
| `apps.edit` | `apps.manage` | `{app, name?, plan?, checks?, checksPaused?: {on, reason}, database?: Database, test?, health?, keep?: {working, failed}, build?: {memoryMB, minutes, variables: string[], packages: boolean}, group?, order?}` → App with `before` for the undo |
| `apps.database.set` | `apps.manage`, Critical (DEP-11), object = app | `{app, name, database: Database \| null}` → App |
| `apps.triggers.set` | `apps.manage`, fresh | `{app, env, trigger: Trigger}` → `{app: App, address?, secret?}` (secret only once) |
| `apps.triggers.pause` | `apps.manage` | `{app, env, paused}` → App; also ends a freeze (`frozen: false`) |
| `apps.triggers.test` | `apps.manage` | `{app, env}` → `{host: HostOut, asks: boolean, reached?: string}` |
| `apps.host.set` | `apps.manage`, fresh | `{app, user?, secret}` → App; access data for the code host, kept sealed |
| `apps.env.set` | `apps.manage` | `{app, env, label?, colour?, strict?, values?, strategy?, finishSec?, trial?, watch?, data?, new?}` → App |
| `apps.env.compare` | `apps.read` | `{app, a, b}` → `{variables: [{name, a, b}], plan: string[], release: {a?, b?}}`; a/b: `same differs missing secret` |
| `apps.env.remove`, `apps.env.back` | `apps.manage`, Disrupt / Change | `{app, env, name}`; can come back for 7 days |
| `apps.maintenance` | `apps.deploy`, Disrupt, object = app | `{app, name, env, on, text?, until?, people?}` → App |
| `apps.stop`, `apps.start` | `apps.deploy`, Disrupt / Change | `{app, name, env, visitors?: notice\|redirect\|nothing, to?}` → job |
| `apps.end.plan` | `apps.delete`, View | `{app}` → `{addresses[], callers[], databases[], secrets[], kept: Usage, triggers[], releases}` |
| `apps.delete` | `apps.delete`, Destroy, fresh | `{app, name, backup, visitors, to?, addresses, secrets, kept}` → job → `{removed[], stayed[], copy?}` |
| `apps.forget` | `apps.manage` | `{app}`: only while nothing was ever released |

## Releases

| Action | Permission | Input → answer |
|---|---|---|
| `releases.versions` | `apps.read` | `{app, fetch?}` → `{refs[], commits: CommitInfo[], releases: Release[]}`: what can be chosen |
| `releases.preview` | `apps.deploy`, View | `{app, env, version: Version}` → Preview |
| `releases.start` | `apps.deploy`, Critical (DEP-04), object = app | `{app, name, env, version, anyway?: string[], reason?, short?}` → `{run, job}` |
| `releases.promote` | as `releases.start` | `{app, name, from, to, anyway?}` → `{run, job}`; the same bytes, never a build |
| `releases.back.plan` | `apps.deploy`, View | `{app, env, release?}` → `{release, back: Release[], lost: CommitInfo[], database: Change[], settings: [{name, change: value\|added\|removed\|gone}], nearest?}` |
| `releases.back` | `apps.deploy`, Disrupt, object = app | `{app, name, env, release?, settings: then\|today, group?}` → `{run, job}` |
| `releases.reason` | `apps.deploy` | `{run, reason}` |
| `releases.list` | `apps.read` | `{app, env?, person?, result?, from?, to?, search?, after?, limit?}` → `{runs: Run[], more, marks?: Mark[]}` |
| `releases.get` | `apps.read` | `{run}` → Run with `steps[]`, `changes: CommitInfo[]`, `checks: Checked[]`, `release: Release` |
| `releases.compare` | `apps.read` | `{app, a, b}` (releases) → `{commits: Commits, variables: [{name, change}], packages: [{name, from?, to?}], runtimes: [{lang, from?, to?}], image?: {from?, to?}, files: string[]}` |
| `releases.log` (stream) | `apps.read` | `{run, step?, after?, only?: steps\|all\|errors}` → `{lines: [{n, step, at, bad?, text}]}`, `{step: RunStep}`, `{quiet: ms}` |
| `releases.log.save` (down) | `apps.read` | `{run}` → the whole text |
| `releases.output` (stream) | `apps.read` | `{app, env, release?}`: what the running program writes, for `<LogView>` |
| `releases.stop` | `apps.deploy` | `{run}`; before the switch only |
| `releases.star` | `apps.manage` | `{release, star}` → Release |
| `releases.clean.plan`, `releases.clean` | `apps.manage` | `{app}` → `{usage: Usage, removable: [{release, frees}], room}`; `{app, releases[], store?}` → job |
| `releases.look` | `apps.read` | `{app, env}` → `{points: [{at, requests, errors, ms, memoryMB}], marks: Mark[]}`: the hours around releases |

## Types

- App: `{id, name, project, projectName, account, mine, style, plan, checks[], health: {row: 1..10, withinSec: 10..900}, checksPaused?, database?, test?, keep, build, group?, order, state, envs: Env[], host?: {kind, name, user?}, createdAt, before?}`; `state`: `new ready live stopped ended`.
- Env: `{name, label, colour, strict, values: development|test|production, data: own|copied|shared, strategy: beside|stop, finishSec, trial: 0..50, watch: {minutes, signs: (checks|restarts|errors|slow)[], then: back|tell}, trigger?: Trigger, frozen?: {since, why, until?}, live?: Release, standby?: Release, now?: State, addresses: [{id, name, state}], maintenance?: {since, text, until?, over}, run?: Run, last?: Run, stopped}`.
- `build.variables` are the names that the build receives (all others stay away from it); `packages`: network only for sources of packages. `memoryMB`/`minutes` 0: as in the settings.
- One release can be live in several environments at once (after `releases.promote`), each with its own program and port.
- Trigger: `{when: push|tag|checks, branch?, tags?, paths[], how: message|ask, paused, seenAt?, last?, problem?: Fault, refused: number}`.
- Database: `{step: Step, when: before|after, copy: boolean, minutes: 1..240}`.
- Version: `{kind: commit|tag|branch|image|release, value}`.
- Release: `{id, app, commit?, subject?, author?, ref?, image?, state, star, worked, size, files, digest, builtMs, createdAt, plan, tools: Runtime[]}`; `state` as in the life cycle: `building built checking live standby stored rejected removed`.
- Run: `{id, app, env, envLabel, kind: release|back|automatic|promote|trial, origin: person|push|tag|watch, person?, release, former?, state: waiting|running|watching|done|failed|stopped|reversed, step, startedAt, switchedAt?, endedAt?, error?: Fault, reason?, asksReason?, skipped?: CommitInfo[], dbCopy?, job?}`.
- RunStep: `{id, title, kind: fetch|build|store|database|start|check|test|switch|finish|watch, state: waiting|running|done|failed|skipped, startedAt?, ms?, lines, cut?, cause?: {n, key, text}}`; `cause` is the line that looks like the reason, `key` a known error with an explanation (`releases.known.<key>`).
- Preview: `{commit, commits: Commits, plan: string[], variables: {missing: [{name, in: string[]}], changed: string[], shared: string[]}, database: Changes, points: Point[], warnings: string[], built?: string, room: Room, running?: Run, frozen?}`.
- Point: `{id, state: ok|open|warning, required, data?}`; ids: `health address variables secrets database backup alert tested memory disk trusted easy-check foreign-check mail container-address`.
- Need: `{name, needed, asked, envs: {<env>: set|secret|missing}}`. Room: `{memoryMB, needMB, diskMB, needDiskMB, tight}`. Mark: `{at, kind: release|back|alert, title, run?, alert?}`.

`anyway` names warnings that the person has read: `variables memory disk dangerous shared older easy-check`.
Fault data: `DEP-01-E1 {port, real[]}`, `DEP-01-E2 {run, step}`, `DEP-02-E1 {choices[]}`, `DEP-04-E1 {person, run}`, `DEP-04-E2 {env, until?}`, `DEP-05-E1 {memoryMB}`, `DEP-05-E2 {minutes, step}`, `DEP-07-E1 {need, free}`, `DEP-08-E1 {to}`, `DEP-10-E1 {nearest?}`, `DEP-10-E2 {names[]}`, `DEP-11-E1 {step, copy?}`, `DEP-11-E2 {program, pid}`, `DEP-12-E1 {names[], from, to}`, `DEP-18-E1 {folders[]}`, `DEP-22-E1 {room}`, `DEP-23-E1 {apps[]}`.

## Additions asked for by the interface

The app `web/src/apps/releases` is written against the sections above and against these points, where the text above is silent. Everything new is optional for the interface, except 1 to 3.

1. **`apps.try` answers `{run, job}` at once**, like `releases.start`; otherwise the steps of a trial build could not be followed live.
2. **`releases.log`:** `n` counts over the whole run and only grows. `only: "steps"` sends every step and no lines; the interface asks with `{step, only: "all"}` for the lines of each step that is open, the running one too. Without `step`, `all` sends every line and `errors` the lines that look like errors. `quiet` is the time since the last line of the running step.
3. **`Run.release` and `Run.former`** are the whole Release in every list (the interface also survives an id).
4. `App.folder`: absolute path of the project, so that `src/a.ts:12` in a log can open the editor. Left out for people who may not see the files.
5. `App.removed: [{name, label, until}]`: environments that `apps.env.back` can bring back.
6. `apps.edit` also takes `test: null` and `group: ""`, which remove the value.
7. `Trigger.refusals: [{at, why: signature|repository|branch}]`, at most the last ten (DEP-03-E2: "it is listed").
8. `apps.end.plan`: `addresses`, `callers`, `databases` and `secrets` are `[{id, name}]`, `triggers` are `[{env, where}]`. In `apps.delete` the fields `backup`, `addresses`, `secrets` and `kept` are booleans: true removes (or copies first). Databases are never removed here. If `callers` is not empty, `anyway: true` says that the person has seen them; without it the answer is `DEP-23-E1`.
9. `Env.colour` is one of `graphite blue teal green amber orange red magenta`, as for servers. Unknown values are drawn in the usual colour of the kind.
10. `Preview.plan` and `apps.env.compare.plan` hold the names of the fields of Plan that differ (`steps`, `start`, `runtimes`, ...).
11. A freeze stops automatic releases. If a release by hand is refused as well, the answer is `DEP-04-E2`; the interface then offers to end the freeze to people with `apps.manage`.
12. `openApp('domains', {connect: true, project, app, env})` begins an address with the target `{kind: "release", app, env}`.

13. The keys of `cause.key` that have an explanation: `memory disk peer lock package wheel module port variable database types network rights command syntax`; without a key the line itself is shown. `Run.kind` can also be `restart`; `Run.warnings` are `jump left-out no-copy worse easy-check slower`, and `Frozen.why` is `back`, `automatic`, `person` or a sentence of a person.
14. In `releases.look` the field `errors` is percent. The page prefers `Run.before` and `Run.after` for the numbers after a switch.
15. Answers and wishes that came with the server side:
    - `releases.start` and `releases.back` take `group: true`: the applications of the same group follow in their order (going back: in the opposite one). The first failure ends the row.
    - `anyway` of `releases.start` and `releases.promote` is a list of `variables memory dangerous disk copy`. Each belongs to one refusal: `DEP-12-E1`, `DEP-07-E1`, `DEP-DANGEROUS-STEP`, `DEP-22-E1`, `DEP-NO-COPY`.
    - A run also has `warnings[]`, `watchUntil`, `before` and `after` (`{requests, errors, ms, restarts, checkMs?}`), and in `releases.get` `database: Change[]`.
    - `Preview.warnings`: `older jump no-database-step dangerous shared`. For a branch or a tag the preview asks the host, as the release does; a commit that is on the server needs no host.
    - Only the former version waits (an hour) for going back. `EnvView.standby` is this one.
    - A maintenance notice outlives a release; the person ends it.
    - Images refuse secrets among the values of a build (`DEP-SECRET-IN-IMAGE`), and secrets that are handed over as files (`DEP-SECRET-FILES`).
    - `apps.env.set` with `data: "shared"` needs `anyway: true`; without it the answer is `DEP-ENV-SHARED`.
    - Critical and destroying actions need a fresh identity check and the name of the application, as everywhere.
16. `apps.triggers.pause {app, env, frozen: false}` ends a freeze; `paused` only concerns the trigger.
17. **`releases.output` sends the messages of `<LogView>`** (`{seq, entries: [{id, at, text, level?, err?}], live?}`) and takes `text`, `levels` and `speed`, like `projects.log`. With `{lines: [{n, at, s, t}]}` the page "Output" stays empty.
18. `releases.list` also has the trial runs, because `Env.run` and `Env.last` leave them out.

20. `Env.noPass: string[]` names addresses where people of NOVA see a maintenance page as well.
19. The point `container-address` (`data.names`) is a warning: values of a container lead to `localhost`, which is the container itself there.

## Interfaces between modules

DEP offers `core.Use[…](k, "dep")`:

```go
// ServedBy tells DOM where visitors of an environment go now. ok is false if there is no such environment.
ServedBy(app, env string) (t dom.Served, ok bool)
// Environments lists what an address can lead to.
Environments(project string) []dom.Environment // {App, Env, Name, Label, Style, Live}
```

DOM offers to DEP, on `*dom.Module` (target kind `release`: `{kind: "release", app, env}`):

```go
type Served struct {
	Ways     []ServedWay   // {Port int; Weight int}; empty: nothing is live, visitors see the notice
	Folder   string        // static release; excludes Ways
	Single   bool
	Assets   []string      // below Folder: long life in browsers
	To       string        // all visitors are sent to this address (302)
	Closed   bool          // 410 without a page
	Notice   *ServedNotice // {Title, Text string; Until time.Time; People bool} shown instead, with 503 and Retry-After
}
Lead(c *core.Ctx, app, env string, s Served) error        // one exchange with its proof; returns when visitors are there
AddressesOf(app, env string) []Of
Numbers(ctx context.Context, app, env string, port int, from, to time.Time) (Numbers, error) // {Requests, Errors, SlowMs}, port 0: all
```

## Messages of a code host

`POST /hook/<id>` at NOVA's own address or, if NOVA is only reachable through a tunnel, at an address of the application (path `/.well-known/nova-hook/<id>`, answered by the gate).
Signature: GitHub/Gitea `X-Hub-Signature-256`, GitLab `X-Gitlab-Token`. Body at most 1 MB; the answer is 204, 413 (too large) or 429 (too many), and never says whether an address exists or a signature was right. The front door passes it to the public action `releases.hook`.
