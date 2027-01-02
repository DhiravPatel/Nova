# The desktop in stage 1.0 (DSK-02, 05, 06, 10, 13, 14, 16, 17)

The basis is described in `web/README.md`. Reasons: `docs/decisions/desktop.md`. No helper operation.

## State
| Feature | State | Missing |
|---|---|---|
| DSK-02 Arrange windows | complete | |
| DSK-05 Workspaces | complete | – (Projects has the button "Open workspace") |
| DSK-06 Continue on another device | partly | a missing file and two drafts side by side (E1, T05) belong to the editor and were not checked here |
| DSK-10 Appearance | partly | no enforced look (T04): policies come later |
| DSK-13 Phone | partly | no application says yet that it needs a large screen, so E1 appears for none; the terminal has no row of keys |
| DSK-14 Keyboard | partly | own combinations change those of the desktop, not those of single applications; no sheet to print (HLP) |
| DSK-16 Links to objects | complete | |
| DSK-17 Quick settings | partly | no policy can lock a switch (E1) |

## Actions and streams
| Name | Input | Note |
|---|---|---|
| `desktop.layout.get` | – | `layout`, `savedAt`, `damaged`, `server` (the mark for links) |
| `desktop.layout.set` | `layout`, `page`, `keep` | `DSK-ELSEWHERE` if another page is the active one |
| `desktop.layouts`, `.get` | `id` | the last five |
| `desktop.continue` (stream), `desktop.take` | `page`, `device` | who has the desktop |
| `desktop.picture.set` (upload), `desktop.picture` (stream), `.remove` | PNG, JPEG or WebP, 5 MB | `DSK-10-E1` |
| `desktop.link.send` | `link`, `title` | among the person's own messages |
| `desktop.link.look` | `kind`, `id` | deleted when and by whom; without `audit.read` only own deletions |
| `desktop.workspace.get`, `.set` | `project`, `workspace` | `projects.read`, `projects.edit` |

All belong to the person who asks. Links carry the mark of the server as `~`, so that a link to another server can say so.

## Records
The stored layout `{ v: 1, desk, look }` (`dsk_layout`), the last five (`dsk_layout_past`) and `dsk_workspace` for each project belong to the records; `dsk_picture` is in the store that may be lost. In the browser: `nova.look.device`, `nova.phone`, `nova.region`, `nova.zone`; for one tab `nova.page`, `nova.both`, `nova.desk`.

## Home screen
`web/public/nova.json` is the manifest. NOVA opens like an application from the home screen of a phone; it does not work without a connection.
