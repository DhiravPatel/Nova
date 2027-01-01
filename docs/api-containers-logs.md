# Containers, guard, logs: actions and interfaces

Written from the code: `internal/broker`, `internal/modules/{ctr,log}`, `internal/redact`, `internal/logline`. Times are RFC 3339; a place in
a log (`seq`) is microseconds since 1970, for files bytes.

## Containers (`internal/modules/ctr`)

`Ref = {engine: docker|podman, id (64 characters), name}`. The name is what the person saw; it must still fit.

| Action | Permission, risk | Input → answer |
|---|---|---|
| `containers.engines` | `containers.read` | `{}` → `{engines: [{kind, name, state, version, api, storage, logDriver, weak[], missing[], use?: full\|view, lastError?}], accounts[] (only for engine.manage), risky}` |
| `containers.connect` / `.disconnect` | `engine.manage`, Critical, object = name of the engine | `{engine, use: full\|view}` |
| `containers.list`, `containers.live` (stream) | `containers.read` | `{}` → `{first, engines, rows: Row[], gone: id[], use: {id: {cpu, memory}}}`; the stream sends all once, then only what changed |
| `containers.start` `.unpause` | `containers.lifecycle`, Change | `{targets: Ref[], project?, timeoutSec?, include?, reason?}` → job |
| `containers.stop` `.restart` `.pause` | `containers.lifecycle`, Disrupt, object = container or project | the same; `include`: dependents too |
| `containers.inspect` | `containers.read` | `Ref + {view: explained\|raw}` → details, `dependents`, `exception?`, `raw?` (secrets covered) |
| `containers.changes` / `.history` | `containers.read` | `Ref` → `{total, files: [{path, kind}]}` / `[{at, before, state, reason, exitCode, by}]` |
| `containers.reveal` | `secrets.reveal`, fresh, sensitive | `Ref + {variable}` → `{value}`; the audit log holds the name, never the value |
| `containers.logs` (stream) | `containers.logs` | `{targets, from: lines\|time\|start, show: all\|output\|errors} + Ask` → `Message` |
| `containers.guard` | `containers.read` | `{}` → `{policy, rows, exceptions, risky}` |
| `containers.guard.set` | `engine.manage`, Critical, object `container guard` | `{policy}` |
| `containers.guard.allow` | `engine.manage`, Critical, object = container | `{engine, id, name, reason, mark}`; holds for exactly these findings |
| `containers.guard.withdraw` | `engine.manage`, Change | `{container}` |

- States: `created starting healthy running unhealthy paused stopped crashed looping`; `running` = no health check. Reasons of an end:
  `asked forced finished error memory signal not-started`. `asked` and `forced` are wanted stops and never crashes, also with `docker stop`
  beside NOVA (looked up in the engine's own events; if the engine has forgotten them, exit code 137 counts as a crash).
- Events: `container.created`, `.removed`, `.state-changed {from, to, reason, exitCode, by?}`, `.unhealthy`, `engine.connected`.
- Containers of releases: a row has `release {app, env, release}` and `application` (the name that people gave; from `dep`: `AppName(app) string`). Start, stop, restart, pause
  and continue answer `CTR-RELEASE {app, env, release, name, application}`: open the Deployment Center. A variable that came from Secrets cannot be revealed here: `CTR-FROM-SECRETS`.
- Refusal with findings: `CTR-GUARD-ASKS {findings, critical, name}`; send `reason`, or with `critical` make an exception. `CTR-GUARD-REFUSED {findings}`: only an exception by an administrator helps.
- Failed job: `CTR-04-E2 {container, cause, lines[]}` when it ended at once, `CTR-04-E3 {port, owner}` for a taken port.
- Offered to others: `ctr.labels`. Used if there: `prj.folders` = `Folders(ctx) map[project]folder` (then folders of the own project are allowed).
- Development: `NOVA_ENGINE_SOCKET=/path nova dev …`; only read together with `NOVA_DEV_ROOT`.

### Guard (`internal/broker/guard`)

Pure package: settings and facts in, `[]Finding{rule, setting, value, detail, others, admins, critical}` out. An administrator gives a reason
where it `asks`; critical findings need an exception. Border rules also decide when an existing container is started.

| Rule | Others | Administrators | Border |
|---|---|---|---|
| privileged, host-folder, engine-socket, host-network, host-programs, host-areas, kernel-rights, devices, filters-off, kernel-settings, foreign-network, foreign-volume | refused | asks | yes |
| gain-rights, ports (open to everybody), cloud-service | refused | asks | no |
| unknown setting | refused | refused | yes |
| origin (registry not allowed) | refused | refused | no |
| root-inside, memory, fingerprint | hint | hint | no |
| restart | hint | allowed | no |

`gain-rights` that is only not set is a hint for containers that exist. Policy `others`: `strict`, `normal` (open ports become a hint), `own` (chosen from ports, foreign-network, foreign-volume);
`admins: allow` turns `asks` into a hint, except for critical findings.

## Logs (`internal/modules/log`)

| Action | Permission | Input → answer |
|---|---|---|
| `logs.sources` | `logs.read` | `{}` → `{sources: [{kind: service\|kernel\|file, name, service?, path?, size?}], missing?: fault}` |
| `logs.follow` (stream) | `logs.read` | `{kind: service\|kernel\|file\|path, name or path} + Ask` → `Message` |
| `logs.hiding` | `logs.manage` | `{}` → `{patterns: [{id, name, expr, at, by}], finds: [{source, kind, firstAt, lastAt}]}` |
| `logs.hiding.test` | `logs.manage` | `{expr}` → `{lines, hidden, share, own, examples, allowed}`; more than 20 % is refused |
| `logs.hiding.add` / `.remove` | `logs.manage` | `{name, expr}` / `{id}` → the pattern |

- `Ask = {lines?, since?, speed?: "all", text?, levels?: [error warning info debug none]}`.
- `Message = {seq, entries: [{id, at, text, level?, err?, from?, source?, cut?, skipped?}], sources?, live?, resumed?, looked?, rate?}`.
  Above 2,000 lines per second a sample is sent; `skipped` says how many were left out, errors always come. After a break the stream goes on
  at `seq`; if more than 10,000 lines were missed it says so (`gap`).
- `kind: path` is a file that the person's own account may read. Files of services are a fixed table in the helper; no path comes from outside.
- The interface has `LogView` in `@/ui` (`label, stream, input, empty, fileName, ended?, again?`), for every stream with these messages.
- For other modules: `logs.Follow`, `logs.Tail` with `Source{Object, Name, Open, Head, Bytes, Begin}`; `Module.Hide()`; `Module.Stored(ctx, *redact.Prints)`
  registers stored secrets so that they are hidden everywhere.

## Hiding secrets (`internal/redact`)

`New(own, prints...)` builds a `Redactor`; `Mark(kind)` is the text in its place, `[hidden: kind]`; `Stream` also finds secrets that run over
several lines (private keys) or are split. `Prints` keeps only keyed fingerprints of stored secrets, never the secrets. `SecretName(name)`
tells whether a variable looks like a secret. Order everywhere: clean control characters, hide, then filter; so a search cannot test for a secret.

## Tests

- `tools/slot go test -race -timeout 60s ./internal/broker/... ./internal/modules/{ctr,log} ./internal/redact ./internal/logline/... ./internal/helper/log`
- Linux with root: `tools/vm testroot ./internal/helper/log/`; real engine: `tools/vm sh 'sudo docker pull busybox'`, then
  `tools/vm testroot ./internal/broker/ -test.run Real`.
- Interface: `npx vitest run src/apps/containers src/apps/logs src/ui/logview.test.tsx` in `web/`.
