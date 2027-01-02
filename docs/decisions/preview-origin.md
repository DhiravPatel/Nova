# Previews run under the other local name, one at a time

## The problem

A preview shows a program that nobody has examined. It must not act as the person who is signed in to NOVA. Alpha is reached
only through an SSH tunnel, so there are two ports on the person's own computer: 8443 for the desktop, 8444 for previews.
Another port is another **origin** (scripts, storage and answers are separate), but **cookies do not know ports**: a cookie of
`localhost:8443` is sent to `localhost:8444` too. A preview there would receive `nova_session`, and could plant one.

## The decision

The desktop on `localhost` opens previews on `127.0.0.1`, and the desktop on `127.0.0.1` opens them on `localhost`. These are two
hosts and two sites for every browser, so cookies, storage, processes and `SameSite` separate them. Any other name is refused
(`PRV-NAME`) until a second name exists.

The gate relies on this but does not trust it alone:

1. **NOVA's cookies never pass.** Every cookie whose name begins with `nova` (any case, also `__Host-`, `__Secure-`) is cut out of
   each request before it goes to the application, and out of each `Set-Cookie` that comes back. The header is split by hand, because
   Go's parser silently skips what it does not like. Answers before the answer (103) are dropped, because the proxy would pass on
   their headers unfiltered.
2. **The desktop's name is refused.** If a request carries `nova_session` (with or without `__Host-`), NOVA is in use under this name, and nothing is passed on.
3. **Only the two local names are served.** Another `Host` (DNS rebinding) gets 421.
4. **Foreign pages may only open, not act.** `Sec-Fetch-Site`/`Origin` are checked; WebSockets must come from the preview's own origin.
5. **The connection goes to a loopback address only**, checked in Core, on receipt in the gate, and when dialling. No names, no
   proxy settings. So other machines and the cloud's description address (169.254.169.254) cannot be reached. NOVA's ports, ports
   of container engines and databases are refused.

## Access

Core creates a random address (256 bits, 30 seconds, single use, gone with the first try) bound to person, session, port and host.
The gate exchanges it through `core.Internal` for a token that only the browser holds as an `HttpOnly` cookie; Core keeps a digest.
While a preview is used the gate asks Core again every second: session, account state, right, switch, and whether the *same sockets*
still listen. If another program took the port, the whole decision is made again. A refusal cuts open connections. If Core is
silent for ten seconds everything is closed. Measured: cut after 1.7 to 2.0 seconds.

In a frame the cookie is foreign to the page around it, hence `Secure; SameSite=None; Partitioned`. In a tab it is `SameSite=Lax`.
The gate adds the frame attributes to the application's cookies as well.

## Several previews at the same time

All previews share the one other name, and so one origin. Two applications there could read each other's storage and, worse, use
each other's sign-in. We considered:

- *a port for each preview*: every one needs its own tunnel, and cookies would still be shared;
- *a path for each preview*: breaks absolute addresses, separates nothing;
- *`<id>.localhost` for each preview*: the right answer later. It needs a wider `frame-src` in `internal/web`, and Safari
  does not resolve these names everywhere;
- **one port at a time in each session** (chosen). A second port is refused with `PRV-ONE-AT-A-TIME`; the interface asks, then
  opens with `replace`. The same port may be open many times.

When the application changes, the gate answers first with `Clear-Site-Data: "cache", "cookies", "storage"`. A mark (HMAC over person, host,
kind of window and port) shows that the same port was here last, and then its storage stays.

What remains: a **tab** of the earlier preview that is still open is of the same origin as the next one, and a script in it could reach
the new page. The person is told to close it. The mark knows ports, not programs: a different program on the same port finds the old
storage, exactly as on a developer's own computer.

## Special cases

| Case | Rule |
|---|---|
| WebSocket | passed on; origin checked; counted as use, so it ends with the session |
| Redirect | an address of the application itself (`localhost:3000`) is translated to the preview; others stay as they are |
| Service worker | refused, for it would stay between the next preview and its person. Applications that need one cannot be tested here |
| Windows that a preview opens | keep the frame's limits; they are of the preview's origin and have no way to the desktop |
| Tab | opened empty, `opener` removed, then sent to the address |
| Frame | `sandbox` without `allow-top-navigation`: it cannot replace the desktop. `allow-same-origin` is needed for its own storage and harmless, because its origin is not ours |
| Being framed | `frame-ancestors` names only this desktop; the application's own rule and `X-Frame-Options` are replaced |
| `Clear-Site-Data`, `Strict-Transport-Security`, `Alt-Svc` of the application | removed, because they would reach beyond the preview |

## The border test (PRV-04)

Only the browser draws this border, so the test runs there: a page on the preview's origin tries nine ways (cookie, storage, reading
an answer, sending a wish, live channel, parent window, leading the desktop away, a shared channel, a service worker). Core notes by
itself if a cookie or a wish arrives. Previews do not open in a session until it has succeeded for this browser and address.
A failure in an Owner's browser switches previews off for all; another person's failure only closes that person's, since anybody could
otherwise forge a report to switch them off.

The report comes from the person's browser and can be forged by that person, who gains only a weaker border for themselves.

Known limits: cookies that an application sets by script without attributes are dropped inside a frame; Safari does not take `Secure`
cookies from an `http` address, and the page then offers a tab. The tunnel has to carry port 8444 as well.

Previews that are shared with others go another way, with a public name of their own: `shared-previews.md`.
