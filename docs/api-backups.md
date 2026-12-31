# Backups: actions

Module `internal/modules/bkp/plans` (`internal/modules/bkp` keeps NOVA's own records), app `web/src/apps/backups`. Reasons and limits: `decisions/backups.md`. Format at the target: `format-copies.md`. "job" means that the answer is a job.

| Action | Permission | Input → answer |
|---|---|---|
| `backups.overview` | `backups.read` | → `{plans[], targets[], key?, old[], open[], waiting, running?, usual}`; a plan has `health, reasons[], last, lastGood, lastTest, copies, covers[]` |
| `backups.copies` | `backups.read` | `{plan?, project?, copy?, limit?, before?}` → `{copies[], more, fates{}}` |
| `backups.tests` | `backups.read` | `{plan}` → the last 50 tests |
| `backups.size` | `backups.manage` | `{project \| folder}` → `{bytes, files, left[], databases[], partial}` |
| `backups.estimate` | `backups.manage` | `{bytes, keep, targets[]}` → `{first, all, seconds, short?}` |
| `backups.plan.set` | `backups.manage` | `{plan?, name, everything?, projects?, folders?, records?, targets[], every?, at?, weekday?, keep?, test?, missing?, unusual?, paused?, later?}` → `{plan, job?}` |
| `backups.plan.remove`, `backups.plan.back` | `backups.manage` | the plan, and its undo; copies stay |
| `backups.keep.look` | `backups.manage` | `{plan, keep}` → `{fates[], less[]}`: what a rule would do |
| `backups.keep` | `backups.manage`, Destroy | `{plan, name, keep}`: the only way to a rule that lets present copies go |
| `backups.copy.protect` | `backups.manage` | `{copy \| plan, on, why?}` |
| `backups.copy.remove` | `backups.manage`, Destroy | `{copy, name}` |
| `backups.test` | `backups.manage` | `{plan}` → job; the target that waited longest is tested |
| `backups.run` | `backups.run` | `{plan}` → job |
| `backups.target.look` | `backups.targets` | `{target?, name, place}` → what a visit shows, `rating`, `foreign`. An SFTP server without `hostKey` shows only its key; look again with it |
| `backups.target.set` | `backups.targets`, Critical | `{target?, name, place, expires?, anyway?}`; empty access data stay as they are |
| `backups.target.remove` | `backups.targets`, Critical | `{target, name}`; nothing is deleted there |
| `backups.key.make` | `backups.targets`, Critical | `{password?, change?}` → `{words[], ask[]}`, shown once |
| `backups.key.confirm` | `backups.targets` | `{words{number: word} \| text, password?}` |
| `backups.key.enter` | `backups.targets`, Critical | `{target, text, password?}` → `{copies}`; once for each target of another or lost server |
| `backups.browse`, `backups.view` | `backups.read` | `{copy, kind, id, path?}` |
| `backups.history` | `backups.read` | `{kind?, id?, path}` → `{moments[], partial}`: earlier states of a file |
| `backups.restore.files` | `backups.restore`, Critical | `{copy, name, kind, id, paths[], how: beside\|replace, to?, account?}` → job |
| `backups.restore.project` | `backups.restore`, Critical | `{copy, name, project, as: copy\|place, newName?, files?, settings?, oldSecrets?, start?}` → job |

`name` of a copy is its moment in the time of the server (`2026-12-30 03:00`); this is what a person confirms. The object of the key is called `Backup key`.
Contents of others need `backups.restore`; everybody else sees only what the own account owns.

Offered to other modules as `core.Use[*plans.Module](k, "backups")`: `Before` (a copy before something dangerous), `Last` (the last good copy of a project).
The module PRJ offers `"bkp.projects"`, FIL `"files.back"`, and BKP itself `"bkp.records"`.

Databases with a server of their own are parts of the kind `database`: they belong to a plan through their project, through `everything`, or by `databases[]` in the plan. Their part also has `version` and `project`. Restoring them is described in `api-databases.md`. A project that is restored as a copy gets databases of its own; the note `database:<name>` names one that was not brought back.
