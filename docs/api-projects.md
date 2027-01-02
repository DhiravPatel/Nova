# Projects, Git, languages: actions and interfaces

Modules `internal/modules/{prj,git,run}`, their work in `internal/worker/{prj,git,run}`, apps `web/src/apps/{projects,git}`. Everything runs as the person's account.
Why programs run the way they do: `decisions/projects-run.md`. "job" means that the answer is a job; its result stands behind the arrow.

## Projects

| Action | Permission | Input → answer |
|---|---|---|
| `projects.list`, `projects.watch` (stream) | `projects.read` | → `{projects: Project[]}` |
| `projects.get` | `projects.read` | `{project}` → Project |
| `projects.templates`, `projects.template` | `projects.create` | `{template, name?, answers?}` → Template with `files[{path, content}]` |
| `projects.room` | `projects.create` | → `{parent, memory, total, disk, suggested?}` |
| `projects.create` | `projects.create` | `{template, name, answers?, git?, anyway?}` → `{project, job}`; job → `{project, port?, repository?: made\|without-commit, asks?}` |
| `projects.undo` | `projects.create` | `{project}` → Gone; only an own new project, for 24 hours |
| `projects.look` | `projects.create` | `{dir}` → what was recognised, and why; changes nothing |
| `projects.import` | `projects.create` | `{source: folder\|repository\|archive, dir?, address?, name?, trusted?, split?, latest?, access?}` → `{projects[], job?}` |
| `projects.forget` | `projects.create` | `{project}`: only the entry goes |
| `projects.trust` | `projects.edit` | `{project, trusted}` → Project |
| `projects.detect` | `projects.read` | `{project}` → `{apps[]}` |
| `projects.edit` | `projects.edit` | `{project, name?, language?, framework?, parts?, autoStart?, detected?}` → Project |
| `projects.variables` | `projects.read` | → `[{name, set, needed, file?, line?}]`: what the files of the project ask for, never a value |
| `projects.environment` | `projects.read` | `{project, env?}` → `{env, rows[{name, from: nova\|secret\|file\|"", value?, secret?, off?, needed, asked, file?, line?, hint?, private?}], stale[], counts}`; `value` only of values that are not secret |
| `projects.variables.set` | `projects.edit`; for secrets also `secrets.write` | `{project, envs?, name, value, secret?, remove?}` → Project with `before`, `stored`, `hint` for the undo |
| `projects.variables.file` | `projects.edit` | `{project, env?, file}` → `{file, count, absent[]}`; writes a new file `.env…`, ignored by Git, without secrets |
| `projects.start`, `.continue` | `projects.run` | `{project, parts?, freePorts?}` → job |
| `projects.stop`, `.restart` | `projects.run`, Disrupt, confirmation = name | `{project, name, parts?}` → Project, job |
| `projects.log` (stream) | `projects.read` | `{project, part, speed?, text?, levels?}` → messages for `<LogView>`; secrets are hidden |
| `projects.ports` | `projects.read` | → `[{port, part, name, running, open, actual?, project, projectName}]` |
| `projects.ports.set`, `.release` | `projects.edit` | `{project, part, port}` (0 = any free one) → `{port, restart}` |
| `projects.delete.plan` | `projects.delete` | `{project}` → `{name, parts, ports, folder, canFolder, why?, with, bytes, files, newest?, partial, git?}` |
| `projects.delete` | `projects.delete`, Destroy, fresh | `{project, name, folder?}` → job → `{removed[], stayed[], undo?}`; `undo` is for `files.undo` |

- Project: `{id, name, dir, account, source, origin, language, framework, state, missing?, trusted, readOnly, autoStart, decided, startedBy?, createdAt, activeAt, parts[], owner, mine, busy, ports[]}`.
- `state`: `creating incomplete ready running degraded`; `missing`: `choice trust runtime dependencies variables`.
- Part: `{id, name, kind?: static, command, dir?, port, health?, memoryMB?, number?, real?, wanted, now?: {phase: starting|ready|waiting|ended, reason?: stop|exit|crash|memory|lost|start, code, restarts, listen?, startedAt, readyAt?, endedAt?, detail?}}`.
  `number` is the reserved port, `real` the one that the program really uses.
- Fault data: `PRJ-01-E2 {name, path}`, `PRJ-01-E3 {needs, free}`, `PRJ-04-E1 {port, part, project, free}`, `PRJ-04-E2 {part, code, reason, lines}`, `PRJ-04-E3`/`PRJ-02-E2 {variables}`, `PRJ-05-E1 {apps}`, `PRJ-EXISTS {project}`.
- Who sees a project: people whose rights cover it (`projects.read` on the project or on the whole server, `api-people.md`). Everybody else gets `NOT-FOUND`, for every action. Somebody without `projects.read` anywhere gets `NO-PERMISSION` before NOVA looks, and the same words for a project that never existed, so neither answer tells that one exists. Whoever creates a project without having a right on all of them gets the role Developer on it. The Linux account decides only whether files can be used: `PRJ-OTHER-ACCOUNT`.

### Offered to other modules (`core.Use`)

| Name | Methods |
|---|---|
| `prj.ports` | `PortOf(port int) (project, name string, ok bool)`: who uses or has reserved it. `MaySee(person *core.Person, project string) bool`: ask before a name is shown; it follows the grants. `SetPort(c, project string, from, to int) error`: from the next start on; checks NOVA's own ports and other projects. `Of(project string) []Entry` |
| `prj.labels` | `Label(procs.Unit) (name, project, projectName string, ok bool)`, from memory |
| `prj.folders` | `Folders(ctx) map[string]string`: trusted projects by the name that their container stacks carry |
| `prj.shell` | `ShellOf(c, project) (folder string, env map[string]string, err error)`: with the right versions first in `PATH` |

NOVA's own ports (`diag.Port()`, `diag.PreviewPort()`, 8443, 8444) are never given out. Together with the previews: `TestPRJ14_WithPreviews`.

Open the app: `openApp('projects', {project, tab?: 'log'|'dependencies'|'settings'})`, `{create: true, template?}`, `{import: true, folder?}`, `{runtimes: true}`.

## Languages and packages

| Action | Permission | Input → answer |
|---|---|---|
| `runtimes.list`, `.refresh` | `runtimes.read`, `.install` | → `{installed[], languages[{id, name, source, offers[]}], checked, free, storeSize}` |
| `runtimes.install` | `runtimes.install` | `{lang, version}` → job |
| `runtimes.remove`, `runtimes.store.clear` | `runtimes.install` | → `{freed}`; a version goes to the trash for a week; `RUN-06-E1` while somebody needs it |
| `projects.runtimes` | `projects.read` | `{project}` → `{needs[], sets[], last}` |
| `projects.runtimes.set`, `.newer` | `projects.edit` | `{project, lang, version}` → `{before[]}`, input `undo` of the way back |
| `projects.dependencies.plan` | `projects.run` | `{project, manager, mode: update}` → `{plan, changes[{name, from?, to?}]}` |
| `projects.dependencies.install` | `projects.run` | `{project, manager, mode?, plan?, scripts?, allow?, gentle?, build?}` → job → `{changed, total, ms, ran[], asks[], weaknesses[], checked, loose, undo}` |
| `projects.dependencies.restore` | `projects.run` | the lock file from before |

Environments, end of support, unused versions and weaknesses: `docs/v1/run.md`.

Works for npm and pip. Other managers are recognised and named. Installing needs trust and runs in a sandbox without the rest of the home folder.

## Git

Every action takes `{project}` or `{dir}`. Permission `git.use`.

| Action | Input → answer |
|---|---|
| `git.status` | → `{branch, head, ahead, behind, unsent, files[{path, from?, kind, size?}], total, heaps[], modeOnly, doing?, checks[], version, …}` |
| `git.diff` | `{path, from?, commit?, ignoreSpaces?, around?}` → `{hunks[{old, new, lines[]}], binary?, cut?, version}` |
| `git.history`, `git.commit.files` | `{search?, skip?, limit?}` → `{commits[], more}`; `{commit}` → files |
| `git.commit` | `{all? \| files[{path, part?, old?, new?, version?}], message, amend?, skipChecks?, large?, harmless?}` → `{commit, short, files, …}` |
| `git.commit.undo`, `git.discard`, `git.points`, `git.restore` | every loss leaves a copy that `git.restore {point}` brings back |
| `git.ignore`, `git.ignore.modes`, `git.init`, `git.author`, `git.author.set` | |
| `git.news`, `git.fetch`, `git.connect`, `git.address` | |
| `git.send`, `git.receive`, `git.clone` | `{access?: {user?, secret?, keep?}}` → job |
| `git.host`, `git.host.trust`, `git.keys`, `git.forget` | key of an SSH host; own public keys; forget access data |

- Faults that ask for something: `GIT-01-E1 {host, need: password|key|passphrase, user, wrong}`, `GIT-01-E2 {host}` (unknown host key), `GIT-04-E1 {findings[]}` (secrets), `GIT-04-E2` (author).
  In the browser `AccessGate` and `needsAccess` of `@/shared/git` answer the first two.
- Access data live in the memory of the worker, at most one hour if the person wants that. Other credential helpers get nothing.
- Until a project is trusted, nothing from its own Git settings runs: hooks, filters, textconv, fsmonitor, SSH command, helpers.
