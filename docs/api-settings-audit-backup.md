# Settings, audit log, copies of the records (SET, AUD, BKP-14, UPD-09)

Written from the code: `internal/modules/{set,aud,bkp}`, `internal/ctl/records.go`, `internal/core/{audit,audit_chain,settings}.go`.
All actions below need `server.settings`, except where something else is written.

## Settings

| Action | Input → answer |
|---|---|
| `settings.list` (everybody) | → `{settings: Setting[]}`: only what a module has really defined with `k.Setting` |
| `settings.history` (own: everybody) | `{scope: own\|server, key?, before?, limit?}` → `{changes, next?}`, newest first |
| `settings.personal.set` (everybody) | `{key, value, expect?}` → `{before, value}` |
| `settings.server.adjust` (Change) | the same with `reason?`; only settings with `light`, otherwise `SET-IMPORTANT` |
| `settings.server.set` (Critical) | `{key, value, expect?, reason?}`; `confirm.object` is the name of the setting |
| `server.label.set` | `{name, label, colour}` → `{before}`; label: production, staging, test, personal or own words. Shown by `me.get` → `server` |

`Setting = {key, module, name, meaning, kind: bool|int|choice|text, default, value?, changed, hidden?, min?, max?, unit?, options?, personal, mayChange, light, by?, at?}`.
`value: null` puts back to the starting value. `expect` is the value the person saw; if it is not true any more: `SET-CHANGED` with `data {value, by, at}`.
An idle limit longer than the absolute limit: `SET-02-E1` with `data {idleMin, absoluteHours}`. Values that look like a password or key are refused.
Without `server.settings`, texts of the server come with `hidden` and without a value, and nobody sees who changed something.
Event: `setting.changed` (object = key), only for people with `server.settings`. In Go: `k.Settings.Int/Bool/String(key)`, `OnChange(key, fn)`.

A new setting appears by itself. Good words for it belong into `web/src/apps/settings/en.json`: `say.<key>` (what it does), `words.<key>` (what people call it), `option.<key>.<value>`, `unit.<unit>`.

## Low-memory mode (SET-08)

`settings.memory.get` → `{mode: automatic|on|off, low, below, total?, available?, own, suggest?, short?, decisions: [{id, normal, low, unit}]}`; `settings.memory.set {mode}`.
Other modules ask `core.Use[func() bool](k, "set.low-memory")` each time they decide.

## Usage data (UPD-09)

`settings.usage.get` → `{choice: nothing|anonymous-facts, content, bytes, sending: false, ask, added, at?}`; `settings.usage.set {choice}`.
`content` is the exact text. There is no service that receives it, so there is no code that sends it. For the packaging agent: `ask` is true while nobody
has decided about this content; a first-run screen can use both actions. The module `upd` has nothing to do for UPD-09.

## Audit log

All need `audit.read`.

| Action | Input → answer |
|---|---|
| `audit.list` | `{before?, limit?, text?, actions?, person?, module?, risk?, result?, object?, from?, to?}` → `{entries, next, searchedTo?}` |
| `audit.get` | `{id}` → entry with `steps` (both rows with their fingerprints) |
| `audit.choices` | → `{people, modules}` |
| `audit.state` | → `{entries, firstAt, keepDays, looks, check, removed}` |
| `audit.check` | → a job; its result is the report |

Pages go by number: hand `next` back as `before`; 0 is the end. A rare text is searched for a limited time per answer, then `searchedTo` says how far it came.
`result`: done, failed, refused, running, unknown (an intention without a result, "not known whether it finished").
The server does not know the sentences: `web/src/apps/audit/en.json`, `do.<action>`, and the same name in `actions.ts`. An unknown action is named by its feature.
What belongs into the sentence: `c.Target` (the object) and `c.Note("old"|"new", …)`. Never a secret or content.
Events: `audit.chain-broken`, `audit.write-failed` (then every action from Disrupt on is refused).

Test helper for every module (`internal/core/coretest`): `k.Plant(…)` makes a secret, `k.PlantInput(action)` fills every secret-looking field of an action,
`k.NoLeaks()` searches audit, events, jobs, settings, logs and faults. `TestNoModuleLeaksASecret` in `modules/aud` already does it for every registered action.

## Copies of the records (BKP-14)

| Action | Input → answer |
|---|---|
| `records.copies` | → `{copies: [{name, at, why, size}], keepDays, bytes, folder, next, failed?, restored?}` |
| `records.copy` | → a job |
| `records.check` | `{name}` → `{sound, problem?, chainOK, entries, keyFits, keyKnown, …}` |

Folder `<state>/core/copies` (0700, files 0600). Every night at 2:00, before every update, by hand. Each copy is opened, checked with `quick_check` and its audit chain is followed.
Before an update: `core.Use[bkp.Copier](k, "bkp.records").CopyRecords(ctx, "before-update")`. A failed copy raises `backup.missed`.
**The master key is never in a copy.** The copy carries a sealed mark that tells whether the present key fits.

```
sudo nova records list
sudo nova records copy
sudo nova records check [NAME]
sudo nova records restore [--copy NAME | --file PATH] [--yes]
```

`restore` works when the core cannot start: it checks the copy, says what would be lost, stops the parts, keeps the present or damaged file as `set-aside-<time>`,
puts the copy in place, starts and waits until NOVA is healthy. Everybody signs in again. To go back: `restore --copy set-aside-<time>`.
In development, stop `nova dev` first and set `NOVA_DEV_ROOT`.
