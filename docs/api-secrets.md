# Secrets: actions

Module `internal/modules/scr`, app `web/src/apps/secrets`. Reasons and limits: `decisions/secrets.md`. "job" means that the answer is a job.

| Action | Permission | Input → answer |
|---|---|---|
| `secrets.list` | `secrets.read` | `{project?}` → `{secrets[], projects[{id, name, mine, programs[]}], server}` |
| `secrets.get` | `secrets.read` | `{secret}` → Secret with `versions, seen, same, files, searched?, steps?, outside, hide, reason` |
| `secrets.store` | `secrets.write` | `{project?, envs?, name, value \| generate + length, kind?, ends?, note?, hidden?, replace?, use?, anyway?}` → `{secrets[{id, env, version, new}], hints[]}` |
| `secrets.withdraw` | `secrets.write` | `{secrets[]}` as answered by `store`: its undo |
| `secrets.edit` | `secrets.write` | `{secret, kind?, ends?, note?, hidden?, off?, quiet?}` |
| `secrets.assign` | `secrets.write` | `{project, env, name, target, form?: variable\|file, under?, remove?}`; target `*` = all programs |
| `secrets.delete` | `secrets.write`, Destroy, fresh | `{secret, name}` |
| `secrets.reveal` | `secrets.reveal`, fresh | `{secret, name, reason?, n?}` → `{value, hide}` |
| `secrets.rotate` | `secrets.write`, fresh | `{secret, name, value \| generate, how?: continue\|back}` → job |
| `secrets.files` | `secrets.write` | `{project}` → `{files[], kept[]}` |
| `secrets.look` | `secrets.write` | `{project, env, file \| text}` → `{entries[], wrong[], version?, open}`, never a value |
| `secrets.import` | `secrets.write` | the same with `version, pick[{name, secret}], replace?, ignore?` → `{secrets[], plain, same, kept?}` |
| `secrets.file-back` | `secrets.write` | `{project, id}` |
| `secrets.search` | `secrets.read` | `{project}` → `{found, files, whole}` |

Offered to other modules as `core.Use[*scr.Module](k, "scr")`: `Hand` (what a program receives), `Have`, `Prints` (to hide values in output),
`Keep`/`Kept`/`Drop` (own access data of a module). The module PRJ offers `"scr.projects"`.
