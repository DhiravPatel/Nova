# Source control (GIT-02, 06, 07, 08, 09, 10, 12, 16)

App `git` (`web/src/apps/git`). Core: `internal/modules/git`. The work is done by the Session Worker with the rights of the account: `internal/worker/git`. The privileged helper has no operation for it. Reasons: `docs/decisions/source-control.md`.

## State
| Feature | State | Missing |
|---|---|---|
| GIT-02 Connect a code host | complete | tried only with local stand-ins, never with a real host |
| GIT-06 Work with branches | complete | – |
| GIT-07 Combine and solve conflicts | complete | – |
| GIT-08 Put changes aside | complete | – |
| GIT-09 History and origin of lines | complete | – |
| GIT-10 Undo without fear | complete | – |
| GIT-12 Keep secrets out of commits | complete | – |
| GIT-16 Keep unwanted files out | complete | – |

Not part of 1.0: content of LFS is only counted, no signed commits, no pull requests.

## Actions
Every input names the repository: `{project}` or `{dir}`.

| Action | Right | Input → answer |
|---|---|---|
| `git.hosts` | `git.use` | → own connections and those of projects; no secret is ever in an answer |
| `git.hosts.begin` | `git.connect`, fresh identity | `{address, kind: deploy-key\|personal-key\|token\|app, write?, user?, secret?, ends?, ca?, client?}` → connection with the public key, or the page and code of the approval |
| `git.hosts.test`, `.cancel`, `.remove`, `.done` | `git.connect` | `{id}`; `.done` means: also taken away at the host |
| `git.branches`, `.compare` | `git.use` | `{search?, skip?}`, `{branch, with?}` |
| `git.branches.switch` | `git.use` | `{branch, new?, from?, changes?: aside\|take\|stop, anyway?}` |
| `git.branches.rename`, `.remove` | `git.use` | `{branch, name}`, `{branches}` |
| `git.copies.create`, `.remove` | `git.use` | a second working copy beside the first |
| `git.combine.look` | `git.use` | `{branch, how: merge\|on-top\|squash}` → commits and files that will collide; changes nothing |
| `git.combine`, `.finish` | `git.use` | → job → `{open, solved, commit, check}` |
| `git.combine.cancel` | `git.use` | back to the state before |
| `git.conflict`, `.solve`, `.reopen` | `git.use` | `{path}`; `{path, version, take?: mine\|theirs\|hand, choices?: [{n, take, text?}]}` |
| `git.conflict.relock` | `git.use` | `{path}` → job; makes a list of exact versions anew; needs trust |
| `git.asides`, `.files`, `.diff`, `.put`, `.bring`, `.remove` | `git.use` | `{name?, new?}`; `{id, files?, conflicts?, keep?}` |
| `git.origin`, `.origin.skip`, `git.file.then`, `git.deepen` | `git.use` | who wrote which line; the file as it was; loads missing history |
| `git.undo.look`, `git.undo`, `git.formers` | `git.use` | `{what: last\|commit\|file\|since, commit?, path?, message?}` |
| `git.finds`, `.scan`, `.harmless`, `.move` | `git.use` | findings name place and kind, never the value; `.move` puts the value into the secret store |
| `git.ignore.look`, `.why`, `.set` | `git.use` | `{add?, remove?, mine?, recorded?, anyway?}` |

The actions of the Beta (`git.status`, `.commit`, `.clone`, `.send`, …) stay as they were.

Events: `git.host-connected`, `git.branch-changed`, `git.merged`, `git.restored`, `secret.found-in-code`, besides those of the Beta.
Settings: `git.fetch-regularly`, `git.when-both-sides-changed`, `git.search-for-secrets-before-a-commit`, `git.safety-points`.

## Between modules
| Name | Form | Direction |
|---|---|---|
| `git` | `*git.Module` with `BranchWith`, `Keys`, `OpenFinds` | offered: RUN makes a branch with an upgrade; SEC reads open findings and can read the age of keys |
| `scr` | `Keep`, `Take` and `PrintsOf` | used: keys and tokens lie in the secret store |
| `run` | `Check`, `Relock` | used: the check of the project after combining, and lock files |
| `logs.programs` | `logs.Origin` | used: is a program running from this folder |

## Records of Core
`git_authors`, `git_marks` (findings that were called harmless, with the reason), `git_ways`, `git_finds` (result of the last look, without values), `git_hosts` (connections; the secret half lies sealed in the secret store).

## Untrusted repositories
- Until the project is trusted, hooks, configured programs, filters and drivers of a repository do not run, and a setting that NOVA does not know is refused.
- Names of branches are used as full references or pass a rule, so none is taken for an option. Addresses that begin with a minus or name another program for the transfer are refused.
- Access data travel in the body of one call and reach git through a private socket. They are never in an argument, a variable, a file, a log or a record. A password inside an address is taken out before anything is stored or shown.
