# Shapes that the interface expects from the server

Written for whoever builds the server side. The browser side is in `web/src/shell`; a working example of every answer is in
`web/src/mock/desktop.ts` and `web/src/mock/server.ts`. JSON is camelCase, times are RFC 3339 UTC.
All actions below: feature DSK-xx as named, permission `core.SignedIn` unless something else is said. Unknown extra fields in answers do no harm.

## 1. Layout (DSK-01, DSK-03)

`desktop.layout.get {}` → `{"layout": Layout | null}`, `null` at the first visit.
`desktop.layout.set {"layout": Layout}` → `{}`. Risk Change, `Quiet: true`, no confirmation.

The layout is one opaque JSON object for each person. Store and return it unchanged; do not check its fields, the browser does that when reading.
Accept only an object, at most 256 KB. The last writer wins. It arrives at most about once a second while windows are being moved, and once with `fetch(keepalive)` when the page closes.

```jsonc
{ "v": 1,
  "desk": {
    "windows": [{ "id": "a1b2c3d4", "app": "files", "params": {"path": "/srv"}, "title": "srv", "mode": "free|max|left|left3|left6|right|right3|right6", "min": false,
                  "rect": {"x": 40, "y": 30, "w": 880, "h": 580, "aw": 1440, "ah": 800} }],
    "stack": ["a1b2c3d4"], "pins": [{"app": "files"}, {"object": {"kind": "project", "id": "…", "name": "shop"}}], "sizes": {}, "used": {}, "recent": [] },
  "look": { "theme": "device|light|dark|contrast", "density": "comfortable|normal|compact", "textSize": 100, "motion": "device|full|reduced|none",
            "windowStyle": "windows|single", "dockPosition": "bottom|left|right", "dockHides": false, "restore": "everything|nothing",
            "interrupting": "errors|normal|everything", "quiet": null, "connectionDetail": "symbol|delay" } }
```

The personal settings `dsk.*` of the catalogue live in `look`. A settings application changes them with `useLook()` and `setLook()` from `@/sdk`, not with an action of its own.

## 2. Notifications (DSK-07)

```jsonc
Notification = {
  "id": "…", "at": "2026-01-31T10:00:00Z",
  "severity": "info|success|warning|error|critical",
  "kind": "job|request|alert|news",     // job: the end of the person's own long job; request: a person or program waits for an answer
  "module": "FIL",                       // decides which symbol in the dock is marked
  "title": "One sentence.", "body": "optional",
  "object": {"kind": "service", "id": "…", "name": "nginx"},   // optional; opened with one click
  "project": {"id": "…", "name": "shop"},                     // optional; groups the list
  "count": 1,                            // equal causes are combined on the server; the number goes up, the id stays
  "read": false,
  "settledAt": "…", "settledBy": "Sam",  // optional: the cause is gone, or somebody has handled it
  "actions": [{"label": "Restart nginx", "action": "services.restart", "input": {"id": "…"}}] }  // optional; sent as a normal wish with all its checks
```

- `notifications.list {"before"?: "<at of the oldest known>", "limit"?: 100}` → `{"items": [Notification], "unread": 3, "more": false}`, newest first, 90 days of history.
- `notifications.read {"ids": ["…"]}` or `{"all": true}` → `{}`. Quiet Change. Send the changed notifications on the stream, so that other devices follow.
- stream `notifications {}` → every message is one complete `Notification`, new or changed. The list is not repeated at the start; the browser reads it with `notifications.list`. `gap` as usual.
- Never create a notification for a person without the right to its object. Combine by cause, not by text.
- The interface shows a notification on top of the work if it is new, or its `count` went up, and it is `error`, `critical` or `kind: request`, or `kind: job` (setting "own jobs").
  So create `kind: "job"` for jobs that ran longer than about ten seconds, and also for failed ones. The interface itself announces no ends of jobs.

## 3. Search (DSK-04)

`search.query {"text": "ngin", "limit": 40, "project"?: "<id>"}` → `{"results": [Result], "rebuilding"?: true, "suggestion"?: "nginx"}`

`Result = {"kind": "file|folder|project|container|service|setting|help|…", "id", "name", "place"?: "/etc/nginx", "state"?: "running", "project"?: "<id>"}`

- Best first, only what the person may see, first answer within 100 ms. With `project`, its results come before the others.
- `id` is what the application behind `kind` expects in `opens`: for files the full path.
- `state` and `place` are shown as they are. `suggestion` only if there are no results (error DSK-04-E2). `rebuilding` shows DSK-04-E1.
- If the action does not exist (`NOT-FOUND` or `UNKNOWN-ACTION`), the search shows applications and actions without a message.
- Applications and their commands are searched in the browser and are not part of the answer.

## 4. Mark of the server (DSK-11)

`server.label.set {"name": "web-1", "label": "production", "colour": "red"}` → `{"before": {"name", "label", "colour"}}`. Permission `server.settings`, Risk Change, no confirmation; `before` is sent back for undo.

- `label`: `production`, `staging`, `test`, `personal` in small letters, or an own text of 1 to 20 characters. `name`: 1 to 40 characters.
- `colour`: `graphite`, `blue`, `teal`, `green`, `amber`, `orange`, `red`, `magenta`.
- Emit `server.labelled`; every open desktop then asks `me.get` again. `me.get.server.production` is true exactly for the label `production`.

## 5. Identity check (IAM-05)

Used by `web/src/gate/identity.tsx`, which the sign-in agent may change together with these shapes.

- `iam.confirm.options {"action": "containers.remove"}` → `{"methods": ["passkey", "code"], "passkey"?: PublicKeyCredentialRequestOptionsJSON}`; a new challenge each time. An empty list shows IAM-05-E2.
- `iam.confirm {"action", "code": "123456"}` or `{"action", "passkey": AuthenticationResponseJSON}` → `{"confirmedUntil": "…"}`, or a fault such as IAM-05-E1.
- `iam.signOut {}` ends the session. The page is loaded again afterwards.

## 6. Additions to what the contract already describes

- `GET /api/v1/hello`: optional `"startedAt"` (start of Core). If it changes, the desktop says "The server restarted and is back" (DSK-09-E2). A changed `version` shows "A new version is running" (DSK-09-E3).
- `POST /api/v1/up/{action}`: the answer is one JSON message per line, `{"data": …}` or `{"error": Fault}`; the last one is the result.
- `POST /api/v1/wish/{action}` is used whenever the live channel is not open. A wish whose answer was lost is repeated with the same `idem` for up to ten seconds, also across the two ways.
- Stream `events`: events used by the desktop itself are `person.role-changed`, `role.changed`, `grant.expired`, `module.switched`, `server.labelled` (reads `me.get` again) and `project.deleted` (marks a pinned project).
- `seq` must grow within one subscription; jumps are fine. After a reconnection the browser sends `after`, and the count may start again.
- `jobs.get` → `Job` with `"log": ["line", …]`. `Job.person` separates "Mine" from "Everyone's".
- `me.get.permissions` is a complete list of names; there is no wildcard.
