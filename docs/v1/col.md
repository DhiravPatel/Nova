# Working together (COL-01, 02, 04, 06, 07)

Decisions: `docs/decisions/together.md`. No helper operation and no worker part of its own. Interface: `web/src/apps/together`, the button "Who is here" and the banner of shared shells in `web/src/shell/{here.ts,Here.tsx}`.

## State
| Feature | State | Missing |
|---|---|---|
| COL-01 Presence | complete | |
| COL-02 Shared shell | complete | |
| COL-04 Comments | partly | shown in the app and from the menu of a window, not beside the line in the editor |
| COL-06 Activity | complete | |
| COL-07 Helpers from outside | partly | the shells in which a guest typed are not recorded; a limited key for a tunnel does not come with the link |

Not tested: an installed package (`web/e2e-real/together.spec.ts`).

## Actions and streams
| Name | Feature | Right | Note |
|---|---|---|---|
| stream `presence.watch {window}` | COL-01 | signed in | for each reader only what they may see; `COL-01-E1` under heavy load |
| `presence.open {window, open}`, `presence.set {state}` | COL-01 | signed in | things that the sender may not see are dropped |
| `share.people`, `share.start {shell, title, people, minutes, earlier}`, `share.allow` | COL-02 | `collab.terminal` | type `share`, with a fresh identity; an elevated shell only to look (`COL-02-E1`) |
| `share.remove`, `share.end` | COL-02 | `collab.terminal` | at once |
| `share.list`, streams `share.watch`, `share.attach` | COL-02 | signed in | only shares in which one is |
| `comments.list`, `.project`, `.people`, `.add`, `.edit`, `.remove`, `.done` | COL-04 | `collab.comment` and sight of the thing | what cannot be seen is `NOT-FOUND`; `COL-SECRET` if the text looks like a secret |
| `activity.list`, `activity.weekly` | COL-06 | `projects.read` | joined lines; `COL-06-E1` with the next longer period |
| `helper.list`, `.invite`, `.change`, `.end` | COL-07 | `collab.guest` | always with an end; the report names what the guest did and which secrets they were shown |

Settings: `col.show-presence`, `col.longest-shared-shell`, `col.outside-helpers`.

## Records
`col_person` (state, weekly summary), `col_comment`, `col_mention`, `col_activity` (from events, without values), `col_helper` (a visit and its report). Presence and shares are only in memory: a restart of Core ends every share.
