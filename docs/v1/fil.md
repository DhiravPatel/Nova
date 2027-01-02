# File Manager in 1.0 (FIL-10 to 14, 16, 19, 22, 23)

Alpha part, names as bytes, uploads and downloads: `docs/api-files.md`. Protected files: `docs/decisions/protected-files.md`.

## State
| Feature | State | What is missing |
|---|---|---|
| FIL-10 Search for files | complete | – |
| FIL-11 Change owner and permissions | complete | Which people are affected is not shown: PRM offers nothing for it. |
| FIL-12 Compress and extract | complete | Registering an unpacked project is not offered (PRJ). |
| FIL-13 Change protected files | complete | – |
| FIL-14 Properties and checksums | complete | – |
| FIL-16 Favourites, recent items, labels | complete | – |
| FIL-19 See changes as they happen | complete | Change marks (GIT) and a rebuild (DEP) do not use it. |
| FIL-22 Tabs and two panes | complete | – |
| FIL-23 Drag into other programs | complete for 1.0 | Editor, terminal and databases take files. Containers follows with CTR-26, which belongs to 1.x. |

Volumes of containers are a place at the side (right `volumes.manage`). The engine is asked only when the place is opened, and a volume opens in Containers.

Trials on an installed package: `web/e2e-real/files.spec.ts` passes.

## Actions
| Actions | Feature | Right |
|---|---|---|
| `files.archive.look`, `.extract`, `.compress` | FIL-12 | `files.read`, `files.write` |
| `files.owners`, `files.rights.plan`, `files.rights`, `.history`, `.back` | FIL-11 | `files.permissions` |
| `files.rights.raised`, `.raised.back` | FIL-11 | `files.elevated`, fresh |
| `files.elevated.read`, `.versions`, `.save`, `.restore` | FIL-13 | `files.elevated`, fresh for reading |
| `files.marks`, `files.favourite.*`, `files.recent.*`, `files.label.*`, `files.labelled` | FIL-16 | everybody who is signed in, own items only |

## Streams
`files.search` (FIL-10), `files.folder` (FIL-19; `deep` follows everything below), `files.follow` (end of a growing file), `files.size`, `files.checksum` (FIL-14).

Events: `archive.extracted`, `file.permissions-changed`, `file.elevated-saved`.

## Records
`fil_rights` (earlier owners and modes, 30 days), `fil_favourites`, `fil_recent`, `fil_labels`, `fil_labelled`; volatile `fil_sizes`. Settings: `fil.hidden-files`, `fil.trash-keeping-time`, `fil.trash-size`, `fil.versions-kept`, `fil.largest-upload`.

## Operations of the helper
`fil.protected-read`, `-write`, `-versions`, `-restore`; `fil.rights`, `fil.rights-back`. Everything else runs in the worker under the person's account.

## Offered to others
`files.back` (earlier values for the overview of ways back). A program takes dropped files with `accepts` in its `index.ts` (`web/src/sdk/drag.ts`).
