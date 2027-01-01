# System Monitor, alerts, notifications: actions and interfaces

Shapes of notifications, layout and search: `web-server-shapes.md`. Times are RFC 3339 with milliseconds unless they are named
`…Ms` or stand in a row of a curve (milliseconds since 1970). A missing value is left out, never 0 and never `null`.
The additions of Stage 1.0 (explanations, project use, checks, own rules, answers, quiet times, sign of life) are in `v1/mon.md` and `v1/alr.md`.

## System Monitor (`internal/modules/mon`)

| Action | Permission | Input → answer |
|---|---|---|
| `mon.health` | `metrics.read` | `{}` → `{state, reason, value, object, cause?, since, at, values, usual, learning, machine, uptimeMs, disks, top, intervalMs, problem?}` |
| `mon.live` (stream) | `metrics.read` | `{}` → `{seq, at, values, state}`; every 2 s while somebody watches |
| `mon.history` | `metrics.read` | `{series[1–12], from, to?, points?, compare?}` → `{stepMs, began, series: {name: [[at, min, average, max]]}, before?, marks, notice?}` |
| `mon.series` | `metrics.read` | `{}` → `{series[], used, limit}` (bytes of the history) |
| `mon.marks` | `metrics.read` | `{limit ≤ 100}` → `[{at, name, object, by?, detail?}]` of the last 7 days, only what the person may see |
| `mon.programs` (stream) | `processes.read` | `{show: own\|all}` → `{seq, kind: all\|change, at, total, programs[], values: [[id, cpu, memory, read, write, threads]], gone[], units[], cores, memory}` |
| `mon.program.end` | `processes.control` | `{id, start, name, how: ask\|force\|pause, children}` → `{state, count, left, unit?, notice?}`; Disrupt, confirmation = `name` |
| `mon.program.priority` | `processes.control` | the same with `how: lower\|normal\|continue`; Change |

- `state` of the health: `ok starting warning critical silent waiting`. `reason`: `disk-full disk-filling disk-files memory disk-slow processor stolen service-failed container-unhealthy …`.
- `machine.simulated: true` means invented values (`nova dev` without Linux). The interface must say so.
- Curves: `cpu cpu.wait cpu.steal load mem.used mem.cache swap.used press.cpu press.mem press.memf press.io press.iof disk.read disk.write disk.busy net.in net.out` and `fs:<mount>` (percent).
- `state` after an action: `ended asked waiting-for-disk paused running lowered normal gone`. Programs of others need `server.power` as well. Processor use is in percent of one core; `read`/`write` are -1 if not known.
- Settings: `mon.measuring-interval`, `mon.history`, `mon.space-for-history`. Events: `health.changed`, `process.ended`.

For other modules, `core.Use[*mon.Module](k, "mon")`: `Now()`, `OnReading(fn)`, `AddFindings(fn)` (troubles for the health sentence),
`Usual(series)`, `Day(mount, window)`, `Top(n, less)`. Who knows better names provides `"ctr.labels"`, `"svc.labels"` or `"prj.labels"` with
`Label(u procs.Unit) (name, project, projectName string, ok bool)`; it must answer from memory. Tests: `mon.RegisterWith(meter.NewSim(now), now)`.

## Alerts (`internal/modules/alr`)

| Action | Permission | Input → answer |
|---|---|---|
| `alerts.overview` | `alerts.read` | → `{open: Alert[], recent: Alert[], outside, lastTest?, reminder?}` |
| `alerts.get` | `alerts.read` | `{id}` → Alert with `history: [{at, before, after, person?, note?}]`, `earlier: Alert[]` |
| `alerts` (stream) | `alerts.read` | → `{open, critical}` at every change |
| `alerts.take`, `alerts.postpone {minutes 15–10080}`, `alerts.close {note}` | `alerts.respond` | `{id, …}` → Alert |
| `alerts.rules` | `alerts.read` | → `{set, effective, rules: Rule[], missing}` |
| `alerts.rule.set` | `alerts.manage` | `{id, on, threshold}` (0 = value of the set) → `{before}`, the input that takes it back |
| `alerts.set.choose` | `alerts.manage` | `{set: by-label\|calm\|normal\|strict}` → `{before}` |
| `alerts.channels` | `alerts.channels` | → `Channel[]`, never a secret; `hint` is the host of a secret address |
| `alerts.channel.save` | `alerts.channels`, fresh | `{id?, name, kind, severity, config, secret?}` → Channel; without `secret` the present one stays |
| `alerts.channel.test`, `.confirm {code}` | `alerts.channels` | `{id, name}` → Channel |
| `alerts.channel.remove` (fresh), `.restore` | `alerts.channels` | `{id, name}`; a removal can be undone for one day |
| `alerts.deliveries` | `alerts.channels` | `{channel}` → the last 100 `{id, at, kind, severity, state, title, attempts, nextAt?, sentAt?, error?}` |

- Alert: `{id, rule, object, severity: notice|warning|critical, state: open|taken|postponed|resolved|closed, title, first, detail?, value, worst, threshold, unit, began, opened, resolved?, closed?, by?, until?, note?, returned}`.
- Rule: `{id, name, module, severity, first, on, threshold, standard, changed, unit, min, max, afterMs, learning, lastAt?, open}`.
- Channel: `{id, name, kind, severity, config, hint?, hasKey, state: new|asked|works|fails, owner, provenAt?, testedAt?, goodAt?, badAt?, reason?, notice?}`.
- Channel kinds and where their data lie:

| Kind | `config` | `secret` |
|---|---|---|
| `email` | `host, port, security: tls\|starttls\|none, user, from, to[], ownNetwork` | `password` |
| `slack` (Mattermost too), `discord`, `teams` | | `url` |
| `telegram` | `target` (chat) | `key` (bot) |
| `ntfy` | `server, target` (topic) | `key` (optional) |
| `pagerduty` | | `key` |
| `webhook` | | `url`, `key` (optional, for signing) |

A webhook receives `{version: 1, id, text, kind: alert|resolved|mixed|test, server, label, at, severity, alerts[], code?, more?}`,
with `{id, what: open|again|repeat|resolved, rule, severity, title, object, objectKind, began, ended?, detail?, first}` for every alert. With a key it carries
`X-Nova-Time` (seconds) and `X-Nova-Signature: sha256=<hex of HMAC-SHA256(key, time + "." + body)>`. `id` is the same in every repetition.

Settings: `alr.rule-set`, `alr.repeat-critical-alerts` (min), `alr.test-channels`, `alr.messages-per-hour-and-channel`.
Events: `alert.acknowledged`, `alert.rule-changed`, `alert.channel-failed`.

### Contributing conditions
`core.Use[*alr.Module](k, "alerts")`, after registration (in `OnStart`):

- `AddSource(rules []string, fn func(ctx) ([]alr.Condition, error))`: for whoever knows the whole present state, for example all failed services.
  It is asked every 5 s and must answer from memory. An error means "not known": alerts neither begin nor end. This is the best way, because it also ends alerts after a restart.
- `Raise(rule, object, value, detail)` and `Clear(rule, object)`: for single moments.

Without either, these events are understood: `service.failed`, `service.state-changed {to}`, `container.unhealthy`, `container.state-changed {to, by?, exitCode?}`,
`container.removed`, `memory.emergency-stop {largest?}`, `audit.write-failed`, `signin.attack-detected`, `nova.security-notice {concerned}`.
`by` marks a planned change: it never counts as a crash. A rule is only shown when an action of the module that feeds it exists.

## Notifications and search (`internal/modules/dsk`)

- `core.Use[*dsk.Desk](k, "desk")`: `Tell(ctx, person, Note)`, `TellAll(ctx, Note{Need: permission})`, `Settle(ctx, cause, by)`. The same `Cause` counts up instead of repeating.
- `core.Use[*dsk.Search](k, "search").Add(dsk.Finder{Name, Kinds, Permission, Find})`. `dsk.NewIndex()` keeps up to 100,000 names ready.
