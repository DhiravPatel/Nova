# Projects (PRJ-06, 07, 11, 13)

Decisions: `docs/decisions/together.md`. No helper operation of its own.

## State
| Feature | State | Missing |
|---|---|---|
| PRJ-06 Variables for each environment | partly | own right for production (chapter 3.4 names none); the editor does not point out missing variables |
| PRJ-07 Share a project | partly | no Linux group and no shared files on disk: the helper has no action for it; teams |
| PRJ-11 Put to rest | partly | packing the folder; giving an address free (it can show a notice or stay as it is) |
| PRJ-13 Readiness list | partly | the point "error pages" (nobody offers it); releases do not yet show what is open |

Export and import of whole projects are not part of the 1.0 slice. Not tested: an installed package (`web/e2e-real/together.spec.ts`).

## Actions
| Action | Feature | Right | Note |
|---|---|---|---|
| `projects.variables.earlier {project, env, name}` | PRJ-06 | `projects.edit` | newest first, the last five; nothing while the name is a secret |
| `projects.members {project}` | PRJ-07 | `projects.read` | the roster only for those who may see people |
| `projects.members.set {project, person, role, until, anyway}` | PRJ-07 | `projects.members` | a person by identity or exact user name; gives a right of PRM for this project, never more than the giver has |
| `projects.members.remove {project, person}` | PRJ-07 | `projects.members` | ends streams at once; answers with the role before |
| `projects.rest.look`, `projects.rest {project, name, address, knowing, noCopy}` | PRJ-11 | `projects.edit` | job; `PRJ-11-E1` with what depends on it |
| `projects.wake {project}` | PRJ-11 | `projects.edit` | job; starts what ran before, and says what it could not bring back |
| `projects.readiness {project}` | PRJ-13 | `projects.read` | a point that could not be checked is `unknown`, never `ok` |
| `projects.readiness.level`, `.decide {project, point, as, note}` | PRJ-13 | `projects.edit` | a decision needs a reason and carries a name |

Setting: `prj.readiness-level`.

## Members from another Linux account
Programs of a project run under its account. Members may start, stop and read the output there, as far as their role allows; the worker of the project's account is asked only for that (`running` and `as` in `members.go`). Files, Git, editing and deleting need the account itself.

## Records
`prj_ready` (level and decisions), `prj_ready_before` (to report only what got worse), `prj_rest` (what ran, for waking up). Members are rights in `iam_right`, not a list of their own.

## Between modules
| Name | Form | Direction |
|---|---|---|
| `prj.readiness` | `func(ctx, project) (level string, open []string, err error)` | offered, for DEP before a release |
| `prj.where` → `Resting(project)` | method | offered; ALR holds planned rules back while a project rests |
| `dom` → `Unproven(project)`, `backups`, `run.support`, `run.weaknesses`, `sec.critical`, `alerts`, `dep.programs` | – | used |
