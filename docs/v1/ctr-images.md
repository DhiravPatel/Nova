# Containers: images, registries, volumes, networks, stacks, cleanup
Scope: CTR-12, 13, 14, 16, 17, 18, 19, 20, 21, 22, 24. Engine, creating and changing containers: `ctr.md`. Why stacks work as they do: `decisions/stacks.md`.

## For other modules: a stack from a Compose text
`internal/modules/ctr/stacks.go`, on `*ctr.Module` (`core.Use[*ctr.Module](k, "ctr")`), inside a job of the caller:

```go
func (m *Module) StackApply(j *core.Job, spec StackSpec, how StackHow) (StackResult, error)
func (m *Module) StackRemove(j *core.Job, engine, name string, volumes []string) (api.StackRemoved, error)
```

- `StackSpec`: `Engine`, `Name` (small letters, digits, `-`, `_`), `Project` (identity, or empty for the server), `Env`, `Title`, `Folder` (below the folder of the project, for files and images that the texts name), `Files` (1 to 10, a later one goes before an earlier one), `Profiles`, `Values`, `Secrets`, `Owner`, `Base`.
- `Owner` is the name of the calling module, for example `apps`. People cannot change or remove such a stack through `stacks.*`; the same module has to give the same owner each time.
- `Base` is the version that exists (0 for a new stack). Another one ends with `CTR-22-E1`, so two changes never overwrite each other.
- `Values` and `Secrets` only need what is new; the rest stays as it was. Secrets lie encrypted in Secrets and are never in an answer, a record or a log.
- Variables are taken in this order: given here, kept with the stack, secrets of the project, plain variables of the project, what the file says.
- `StackHow`: `Pull` (newer images under the same names), `All` (every container anew), `Orphans`, `Adopt`, `ByHand`, `From` (an earlier version with its images), `Write` (the texts go into the project too).
- `StackApply` waits until all parts run. `CTR-21-E3` means: the stack exists and its version is kept, but parts do not work (`data.parts`). `StackRemove` leaves volumes that are not named and lists them in `Kept`.
- The caller checks the right of the person. The guard judges every part in the broker, for the person of the job. Full control over the server is refused here; only `stacks.apply.risky` can allow it.
- A port without an address is published on 127.0.0.1 only.

## Actions
`ref` is `engine`, `id`, `name`. "Job" answers with a job.

| Action | Input | Answer |
|---|---|---|
| `stacks.list` | – | stacks of NOVA and of other programs (`version` 0) |
| `stacks.get` | `engine`, `name`, `version` | files of a version, all versions, names of stored secrets |
| `stacks.check` | as `stacks.apply` | `issues` with their lines, `variables`, `profiles`, `plan`. Changes nothing |
| `stacks.files` | `project` | `folders` with the Compose files of a project, `repository`, `writable` |
| `stacks.apply`, `stacks.apply.risky` | `StackSpec` and `StackHow`, `reason`, `mark` | job: version, parts, `written`, `repository` |
| `stacks.remove` | `engine`, `name` | job: `kept` volumes |
| `images.list` | `engine` | images with users, sizes, store of the builder |
| `images.look` | `engine`, `image`, `project` | what the registry says: fingerprint, processors, `official`, `alike` |
| `images.pull` | `engine`, `image`, `project`, `sure` | job |
| `images.layers`, `images.name`, `images.remove` | `ref`; `add` or `remove`; `names` that were seen | |
| `images.push` | `ref`, `to`, `project` | job |
| `images.build.look` | `project` | commit, build files, names of secrets |
| `images.build` | `engine`, `project`, `name`, `dir`, `file`, `target`, `secrets` (names), `fresh`, `anyway`, `memoryMB`, `minutes` | job: steps with their last 200 lines, also if it fails |
| `images.newer`, `images.newer.check` | – | newer images, `notes` (page of the publisher); the registries are asked at most twice a day for each name |
| `images.follow` | `ref`, `follow` (`fixes`, `small`, `exact`), `how` (`tell`, `window`), `from`, `to` | |
| `images.update` | `targets` (1 to 50), `to`, `large`, `lose` | job, one after another |
| `images.updates`, `images.update.back` | `ref`, `update`, `data` | the way back, 30 days |
| `registries.list`, `.connect`, `.remove` | `engine`, `address`, `user`, `password`, `project` | no answer holds a password |
| `registries.found` | – | accesses that `docker login` or `podman login` left readable in the person's own account |
| `registries.take` | `engine`, `file`, `entry`, `project`, `forget` | tries and stores it; `forgotten`: it is out of the file |
| `volumes.list`, `.create`, `.label`, `.copy`, `.remove` | `engine`, `name`; `folder`, `reason`; `to`, `running`; `data` | |
| `volumes.files` | `engine`, `name`, `path`, `from` | entries in portions, `database` if only looking is allowed |
| `volumes.files.change` | `path`, `do` (`folder`, `rename`, `remove`, `undo`), `to` | `undo`: a mark that goes back as `to` while the helper lives |
| `volumes.files.text` | `path` | text of at most 1 MB, `version` for `volumes.files.write` |
| `volumes.copies` | `engine`, `name` | copies of this volume, or `why` it is not copied as files |
| `volumes.backup` | `engine`, `name` | job: one volume now, to where its project is copied to |
| `volumes.restore` | `engine`, `name`, `copy`, `to` | job: always a new volume |
| `volumes.close` | `engine`, `name` | ends the helper |
| `networks.list`, `.create`, `.remove`, `.join`, `.leave` | `range`, `internal`, `project`; `container`, `aliases`, `reason` | |
| `clean.schedule` | `engine`, `days`, `images`, `networks`, `store`, `when`, `zone` | a schedule in Automation. Only images, networks and the store of the builder, never volumes or containers |
| `networks.test` | `from`, `to`, `host`, `port` | steps: name, address, door, answer |
| `clean.look`, `clean.run`, `clean.keep` | `engine`, `days`, `items`, `store`, `data` | what nobody uses; what went, what stayed and why |

Downloads and uploads: `volumes.files.read` (at most what the file has), `volumes.files.write` (1 GB).

Errors that ask something: `CTR-GUARD-ASKS`, `CTR-22-E1` (somebody was faster), `CTR-22-E2` (changed by hand), `CTR-STACK-FOREIGN` (`adopt`), `CTR-IMAGE-ALIKE` (`sure`), `CTR-UPDATE-LARGE` (`large`), `CTR-10-E2` (`lose`), `CTR-13-E3` (`anyway`), `CTR-18-E2` (`data`), `CTR-VOLUME-RUNNING` (`running`).

## Records
| Table | Holds | Life |
|---|---|---|
| `ctr_stack`, `ctr_stack_version` | stacks; files, plain values, images and results | 50 versions, with the stack |
| `ctr_registry` | address, account, where the password lies in Secrets | until removed |
| `ctr_newer`, `ctr_follow` | last look at the registries; rules | with the container's name |
| `ctr_update` | updates with the earlier image and copies of volumes | 30 days |
| `ctr_volume` | label, size, what was recognised | with the volume |
| `ctr_snap` | copies of volumes made for a backup that runs now | until it ends, or the next start |
| `ctr_stay` | what a person marked to stay | until taken back |

Settings: `ctr.look-for-newer-images` (`never`, `daily`, `weekly`), `ctr.update-containers` (`tell`, `window`).

Events: `image.pulled`, `image.built`, `image.removed`, `container.updated`, `registry.connected`, `volume.removed`, `network.changed`, `stack.deployed`, `stack.changed`, `engine.cleaned`.

## Operations of the Engine Broker
`images.list`, `.look`, `.layers`, `.pull`, `.push`, `.build`, `.name`, `.remove`; `registries.try`; `volumes.list`, `.see`, `.create`, `.remove`, `.copy`, `.files`, `.read`, `.write`, `.close`; `networks.list`, `.create`, `.remove`, `.connect`, `.test`; `clean.look`, `.run`; `stacks.list`, `.plan`, `.apply`, `.remove`. No operation was added to the privileged helper.

Volumes are looked into, and connections are tested, by NOVA's own program (`nova` in the role `volume-look`) in a helper container: no network except for the test, no rights beyond files, read only unless something is changed, gone after a while without use.

## Stacks and the folder of a project
- `env_file`, `secrets.file`, `configs.file`, folders as mounts and images with `build` belong to the folder of the project, or to `folder` below it. The worker of the account of the project reads them. What leads out of the project is refused (`CTR-OUTSIDE`), also through a link.
- At most 50 such files with 256 KB each. Their contents are treated as secrets: they are in no answer, record or log.
- An image with `build` is made from the last commit, before anything that runs is touched. Its name holds a fingerprint of the commit and the build section, so the same state is never built twice. Without a commit the stack is refused (`CTR-NO-COMMIT`). The person also needs `images.build`.
- `write` puts the texts into the project after the stack was carried out. If that fails, the stack still runs, and the job log says so. The page then suggests the commit.

## Not there yet
- CTR-12: signatures of images are not checked. Alternatives for another processor are not named.
- CTR-13: images are built for the processor of this server only. A shell at the state of a failed step does not exist.
- CTR-17: cloud providers with short-lived access need the cloud link (CLD-02, 1.x). A password file of `root` is not found, because that needs an operation that the closed helper list does not name.
- CTR-26 (drag files into Containers) belongs to release 1.x.

## Backups of volumes
CTR offers its volumes to BKP as `bkp.volumes`. A plan for a project or for everything takes them along, each as one archive with owners and rights. A volume in use is copied inside the engine first.

Left out: volumes of databases and of applications from the store (they are copied by their own method), volumes that are folders of the server, empty ones, and those without a name unless somebody gave them a label. The page names the reason. Trying a copy reads and compares it, and starts nothing.

## On purpose
- Images and accesses belong to the whole server (`images.manage`): somebody with a role in one project builds images and uses them, and does not fetch or send them.
- Parts of a stack are updated with their stack.
