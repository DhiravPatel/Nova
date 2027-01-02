# Engineering contract

Binding for everyone who writes code here. The product specification decides *what*; this file decides *how the pieces fit*.
Read your module with `python3 tools/specgen.py slice 1.0 FIL` or single features with `slice 1.0 CTR-05 CTR-08` (features, settings, events,
life cycles, checks; without a stage it prints the Alpha excerpt).

Stages Alpha and Beta are built. The scope is now **Stage 1.0** (chapter 10.4). Features of later stages are not built. Do not leave stubs or
"coming soon" in the interface: a choice that does nothing must not be visible. Much of a 1.0 feature may exist already: compare the code first.

## 1. Parts and processes

One binary, `nova <role>`. Unix sockets only, except the Front Door and the Preview Gate.

| Role | Account | Socket | Package |
|---|---|---|---|
| `web` Front Door | nova-web | TCP 127.0.0.1:8443; `/run/nova-door/door.sock` (peers: accounts of web servers) | `internal/web` |
| `private` | nova-web | TCP with TLS on one private network card, only while that way is chosen (INS-10) | `internal/web/private.go` |
| `core` | nova-core | `core.sock` (peers: nova-web; uid 0 for `admin.*`) | `internal/core`, `internal/modules/*` |
| `worker` | the person's account | `worker-<account>.sock` (peer: nova-core) | `internal/worker/*` |
| `helper` | root, on demand | `helper.sock` (peer: nova-core) | `internal/helper` |
| `broker` | nova-engine | `broker.sock` (peer: nova-core) | `internal/broker` |
| `sender` | nova-sender, on demand | `sender.sock` (peer: nova-core) | `internal/modules/alr/sender`, `internal/carry` |
| `data` | nova-data, on demand | `data.sock` (peer: nova-core) | `internal/db`, `internal/db/wire` |
| `names` | nova-names, on demand | `names.sock` (peer: nova-core) | `internal/names`, `internal/names/wire` |
| `builder` | a new account for each build | `builder.sock`, `builder-narrow.sock` (peer: nova-core) | `internal/builder` |
| `preview` | nova-web | TCP 127.0.0.1:8444 | `internal/preview` |
| `updater` | root, on demand | none | `internal/updater` |
| `ctl` | whoever calls it | talks to core.sock as root | `internal/ctl` |

`nova dev` runs every role as the current user below `./.dev`. Build tag `novadev` adds a development sign-in that is **not compiled into release builds**.

Every process-to-process call is `internal/rpc`: one connection per call, framed, optionally a two-way stream. Core → worker/helper/broker carries a **ticket** (`internal/ticket`): Ed25519, 10 s, single use, bound to audience, operation, account and the SHA-256 of the parameters.

## 2. Core modules

A module is `internal/modules/<code>` with `func Register(k *core.Kernel) error`, listed in `internal/modules/all.go`.

```go
core.Handle(k, core.Action{Name: "files.trash", Feature: "FIL-08"}, func(c *core.Ctx, in TrashIn) (TrashOut, error) { ... })
core.Stream(k, core.Action{Name: "logs.follow", Feature: "LOG-02"}, func(c *core.Ctx, in FollowIn, s *rpc.Stream) error { ... })
```

- `Feature` supplies permission, risk class and fresh identity check from the catalogue. Override `Permission`/`Risk`/`Fresh` only for a sub-action that is weaker or stronger than its feature (listing the trash is `files.read`, View). `Permission: core.SignedIn` = any signed-in person; `Permission: core.Public` = before sign-in.
- If the input has `Object() core.Object`, it names the target. Risk Disrupt and above demand `confirm.object == Object().Name`; Destroy and Critical also demand a fresh identity check. The kernel enforces this, modules do not repeat it.
- The kernel writes the audit entry before and completes it after. Add facts with `c.Note("count", 3)`. Never note secrets or content.
- Reach the other parts with `c.Worker()`, `c.Helper()`, `c.Broker()`: `core.Call[Out](c, c.Worker(), "files.trash", in)` or `core.Open(c, c.Worker(), "term.attach", in)` for a stream.
- `c.Emit("file.trashed", core.Data{...})` — names must be in the catalogue. `k.On("container.*", fn)`; listeners must accept duplicates.
- Work over a second is a job: `k.Jobs.Start(c, core.JobSpec{...}, func(j *core.Job) (any, error) {...})`, returns at once with the job.
- Records: `k.Migrate("FIL", []string{sql...})` — append-only list, table names prefixed with the module code (`fil_trash_policy`). `k.DB` for reads, `k.Tx` for writes.
- Settings: `k.Setting(core.SettingDef{Key: "fil.keep-for", Kind: core.Int, Default: 30, Min: 1, Max: 90})`, read by `k.Settings.Int(key)`. Keys come from the catalogue.
- Errors: `fault.Spec("FIL-08-E1")` for errors in the specification (text from the catalogue); `fault.New(status, "FIL-NAME-TAKEN", message, next)` for others, with a sentence for a person. Raw program output only in `.WithDetail()`.
- Tests: `coretest.New(t, fil.Register)` gives a kernel with a temporary store and `k.As("Developer")` callers.

Operations of the worker, helper and broker register in an `*ops.Registry`:

```go
ops.Handle(r, "files.trash", func(c *ops.Call, in TrashIn) (TrashOut, error) { ... })
ops.Stream(r, "term.attach", func(c *ops.Call, in AttachIn, s *rpc.Stream) error { ... })
```

Input is decoded strictly: unknown fields are refused. The helper has a **closed list**: only operations named in chapter 3.5, no operation that takes a command, never a shell. Programs are called by absolute path with separate arguments, a fixed environment and a time limit.

Paths from people are opened with `os.Root` or `openat`-style calls where a link could redirect them. Never parse output meant for people when a machine interface exists (systemd by D-Bus, engine by its API, `/proc`, `/sys`).
Linux-only code goes in `_linux.go` with an `_other.go` that returns `fault.Unsupported("...")`, so the tree always builds and tests on macOS.

## 3. Browser protocol

All JSON is camelCase. Times are RFC 3339 UTC strings; sizes are bytes; durations are milliseconds with the suffix `Ms`.

**Session**: cookie `nova_session`, on encrypted ways `__Host-nova_session` (HttpOnly, SameSite=Strict, Secure with TLS). Every POST and the WebSocket need an allowed `Origin`; POST also needs the header `X-Nova: 1`.

**HTTP**
- `POST /api/v1/wish/{action}` body `{"input":{}, "confirm":{"object":"name"}, "idem":"uuid"}` → `200 {"data":...}` or `{"error":Fault}` with its status.
- `POST /api/v1/up/{action}?input=<json>` raw body → the action's stream. `GET /api/v1/down/{action}?input=<json>` streams bytes; the first stream message sets `{"name","size","type","inline"}`. Downloads are always sent with `nosniff`, a sandboxing CSP and `attachment` unless the type is on the harmless list.
- `GET /api/v1/hello` (no sign-in) → `{"version","claimed","signedIn","serverName","label","mode"}`.

**Live channel**: `GET /api/v1/live` (WebSocket), one per desktop. Text frames:

| Browser → server | Meaning |
|---|---|
| `{"t":"wish","id":1,"action":"files.list","input":{},"confirm":{},"idem":"…"}` | a wish |
| `{"t":"sub","id":2,"stream":"events","input":{},"after":41}` | start a stream; `after` = last number seen |
| `{"t":"in","id":2,"data":{}}` | control message into a stream (for example resize) |
| `{"t":"unsub","id":2}` | end it |
| `{"t":"ping","at":123}` | answered by `{"t":"pong","at":123}` |

| Server → browser | Meaning |
|---|---|
| `{"t":"result","id":1,"data":{}}` / `{"t":"result","id":1,"error":Fault}` | answer to a wish |
| `{"t":"msg","id":2,"seq":42,"data":{}}` | stream message |
| `{"t":"gap","id":2}` | too much was missed; ask for a fresh state |
| `{"t":"end","id":2,"error":Fault?}` | stream is over. `PART-UNAVAILABLE` with `data.part` = `core`: Core stopped; `useStream` and events ask again by themselves, `openChannel` and `openOnce` do not |
| `{"t":"signedOut"}` | the session ended |

Binary frames in both directions: `uint32 id (big endian)` + payload, for terminals.
`id` is chosen by the browser, unique per connection.

**Fault**: `{"code":"FIL-08-E1","message":"…","work":"…","next":"…","detail":"…","data":{}}`.
Two codes are handled by the interface library, not by applications: `CONFIRM` (`data: {risk, object, typed}`) and `IDENTITY` (`data: {action}`: ask for a passkey or code, call `iam.confirm`, repeat the wish). `SIGNED-OUT` shows the sign-in page and keeps typed text.

**Kernel streams and actions**
- stream `events` → `{"id","at","name","module","object":{"kind","id","name","project"},"data":{}}`, only what the person may see.
- stream `jobs` → `Job` on every change; actions `jobs.list`, `jobs.get {id}`, `jobs.stop {id}`.
  `Job = {id,kind,title,feature,object,state,step,done,total,unit,startedAt,endedAt,error,result,canStop,stopEffect}`; `state`: waiting, running, stopping, succeeded, failed, stopped, interrupted.
- `me.get` → `{person:{id,name,account,fullControl}, roles, permissions, session:{id,confirmedUntil}, server:{name,label,colour,production,lowMemory,version,mode}}`.
- `iam.confirm`, `iam.*` sign-in actions: see the IAM module.

## 4. Interface

`web/` is Vite, React, TypeScript strict. Only these entrances may be used by applications:

- `@/sdk`: `wish(action, input, opts?)`, `useWish(action, input)` (cached read, refetched by `invalidate` or `on: ['file.*']`), `useAction(action)` (mutation; handles CONFIRM, IDENTITY, undo notices), `useStream(name, input, onMessage)`, `openChannel(stream, input)` (binary), `useEvent(pattern, fn)`, `openApp(id, params)`, `notify(...)`, `useMe()`, `can(permission)`, `useWindow()`, `format.*`.
- `@/ui`: the only building blocks (Button, IconButton, Field, Select, Dialog, Menu, Table (virtual), Tabs, Notice, View (the nine states), Progress, Badge, Tooltip, Graph, Tree, Split, Toolbar, ...). An application never makes its own; it asks for a missing one by adding it to `@/ui` with a test.
- `@/i18n`: `useT('fil')`, texts in `web/src/apps/<id>/en.json`. No visible text in code. Whole sentences with `{name}` and `{count, plural, one {…} other {…}}`.

An application is `web/src/apps/<id>/index.ts` exporting `defineApp({id, module, title, icon, permission, component: lazy(...), commands, minWidth, phone})`; applications are found by `import.meta.glob`, so no shared list is edited.

Server text is shown as text. `dangerouslySetInnerHTML`, `eval`, inline scripts and foreign origins are forbidden (lint and CSP).
All of Part 4 of the specification applies: nine states, focus order, 320 px, contrast, reduced movement, verbs on buttons, typed name only for losses.

## 5. Working rules

- Touch only your own folders. A needed change in a shared package (`internal/core`, `internal/rpc`, `internal/ops`, `web/src/sdk`, `web/src/ui`) must be small, backwards compatible and named in your report.
- No new dependency without a reason in your report. Never edit `go.mod` by hand; run `go get` for one package, never `go mod tidy` while others work.
- Tests carry the number of their check: `func TestFIL08_T02_DiskNearlyFull`. A check that cannot run here (real systemd, root) goes to `test/linux/` and is run in the Linux machine.
- Keep commands quick: test your own packages, run independent commands side by side, and never start a full build of everything for a small change.
- Report honestly: what works, what was tested and how, what is missing or differs from the specification.

## 6. Working on this computer

The computer is shared with other heavy projects and is short of memory. Do not touch their processes.

- Prefix every compile, test, type check, lint and browser run with `tools/slot` (two run at the same time, others wait). Use `-timeout 60s` for `go test`. Test only your packages.
- `tools/vm` reaches a disposable Ubuntu 24.04 (arm64) machine: `tools/vm sh '…'`, `tools/vm test ./internal/worker/fil/`, `tools/vm testroot …`. It is shared: use names with your module code, clean up what you start, never reboot it or change its network, SSH or firewall without restoring it. A root test never writes the machine's real files in `/etc` (sudoers, sshd_config, fstab, firewall, apt sources), even if the code under test is supposed to refuse: take the root folder as a parameter and use a copy, or begin the test with `alone.Run(t)` (`internal/helper/alone`), which gives it a copy of `/etc` and a network of its own. Tests that need a systemd which they may change run through `alone.Main(m)` and `alone.NeedsSystem(t)`: a container with its own systemd (Docker in the machine; the image `nova-test-system` stays there as a cache). One wrong check has already cost everybody the root access.
- `tools/slot go run ./cmd/nova dev /tmp/nv-<code>` starts all parts on macOS (`NOVA_PORT`, `NOVA_PREVIEW_PORT` choose ports; pick your own and stop it afterwards).
- No git commands that change something, no commits.

### Shared lists
Several people write at the same time. Change these files only with small exact replacements of your own lines, never by writing the whole file again:
`web/src/apps/audit/{actions.ts,en.json}` (a sentence for every recorded action), `web/src/apps/settings/en.json` (texts of settings), `docs/INTEGRATION.md`.
How far an action reaches (PRM-05) goes in a file of your module: `internal/modules/prm/reach_<code>.go` with `func init() { also(map[string]core.Reach{...}) }`.
The interfaces of stage 1.0 are described in `docs/v1/<code>.md`; decisions in `docs/decisions/`.

### What only shows on an installed server
Core has **no network** there and no right to read foreign files: sockets, ports and addresses belong to the worker, helper, broker, sender, data or names role.
In `nova dev` and in tests this stays hidden. Say in your report which parts need a trial on the installed package, and write that trial in `web/e2e-real/<code>.spec.ts`.
Never ask a real outside service in a test.

## 7. Folders that already exist for each module

`internal/modules/<code>` (Core), `internal/worker/<code>` (fil, trm, edt, git, prj, run, mon, log, sto, prv), `internal/helper/<code>` (session, svc, sto, log, prv, mon, upd, ins), `internal/broker`, `internal/preview`, `internal/updater`, `internal/ctl`, `web/src/apps/<id>`. They are wired already: fill `Register`, do not edit the lists in `all.go`, `worker.go` or `helper.go`. Small inner processes (a keeper of a shell) are added in a file of your own under `cmd/nova/` with `func init() { extra["name"] = … }`.

A module calls another one through an exported Go interface on its package or through an action, never through its tables. If the other module is not there yet, define the small interface you need in your own package, register the provider with `k.Provide("name", value)` / read it with `core.Use[T](k, "name")` at the time of use, and say so in your report.
Core messages of streams may carry `"seq"` (own numbering, for resuming with `c.After`) or be `core.Gap{true}`.
