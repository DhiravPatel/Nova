# Domains: typed wishes, keys that stay, and a yes after the change

Scope of this stage: DOM-01, 02, 03, 06, 08, 10, 12 (1.0). DOM-04, 05, 07, 09, 11, 13, 14 are 1.x and are not built or shown.

**Who does what.**

| Part | Does | Never |
|---|---|---|
| Core (`internal/modules/dom`) | records, decides, plans renewals, resolves applications and containers to ports, probes targets through `nova names` | writes a line in the language of a web server; sees a private key of a certificate |
| Privileged Helper (`internal/helper/entrance`) | checks the state again, renders it, tests, exchanges, reloads, makes and keeps keys, reads present settings | uses the network; accepts raw settings |
| `nova names` (`internal/names`), account `nova-names`, on demand | name servers, certificate authority, opens addresses of this server | keeps anything except proofs that are being shown; carries private keys |
| Preview Gate (`internal/preview/gate`) | answers the web server's question whether a visitor may pass; counts requests | decides alone for longer than five seconds |

**A web server of the system, with its standard form.** Caddy is installed from the system's own packages (as databases are), because the system keeps it up to date. If it is not offered (AlmaLinux without EPEL), nginx is. Settings are ordinary files of that web server in `/etc/nova-entrance`. It is started by the system; if all of NOVA stops, visitors notice nothing except at protected addresses, which stay closed.

**Core sends a model, not a text.** `internal/entrance.State` has only typed fields. `Check` runs in Core and again in the helper; every value is limited to characters that have no meaning in any of the three languages, and is quoted all the same. So a taken-over Core can lead visitors elsewhere, but cannot read files as root, run programs or load modules. Backends are loopback or container networks; NOVA's own ports are refused (DOM-R3), and so is every folder outside of the permitted ones.

**One exchange for everything.** The helper writes a complete new version beside the present one, moves the link `current`, lets the web server test all its settings, reloads, and waits for Core's yes. Core opens the live mark and each changed address through `nova names` and only then says yes. No yes within 20 seconds, a dead Core or a dead helper: the link goes back and the server is reloaded (DOM-R1). An interrupted exchange is found by its mark at the next start.

**Beside a present web server.** NOVA adds one file (nginx, Apache) or one marked line (Caddy, which reads no folder by itself) that includes its folder. Before that, the present settings are tested (DOM-10-E2). Taking over moves a whole file that NOVA understood completely into its keeping; a file with one rule that is not understood is never taken over. Giving back moves it back. Web servers in containers and Traefik are only looked at. Apache gets addresses, redirects and certificates, but neither the gate nor numbers, because it lacks the means; NOVA says so.

**Certificates.** NOVA speaks with the authority itself for all web servers, so there is one place to look, one budget, and the authority's advice when to renew (RFC 9773) also counts where the web server does not know it. The helper makes the key and gives out only a request. Proof is a file on port 80. The proofs over the encrypted port and by DNS are not offered: the first needs a web server that cooperates, the second is DOM-04 and DOM-14. A new name is rehearsed with the test authority first. Renewal: at the advised time, at the latest after two thirds of the lifetime, and never later than leaves room for three attempts (DOM-R2). Attempts after a failure follow after 1, 2, 4, 8, 12, 24 hours, or when the authority says.

**The key of the account at the authority** is a secret of the whole server in SCR and travels with each call.

**The gate.** nginx and Caddy ask over a socket before each request. The person signs in at NOVA's own address, never on the address of the application, and comes back with a pass that works once (DOM-R3). The gate's cookie is cut out of what the application receives, as is a `Nova-User` field from outside. A session at the gate ends with the session at NOVA. If NOVA is only reached through a tunnel, only people with this tunnel can pass, and the page says so. The kind "password" has its own page at the address; the password is kept as a digest and attempts are slowed. An outside provider comes with IAM-14.

**Numbers.** The web server reports each request as one datagram to this server, so a missing receiver slows nobody. It shortens addresses before sending, and never sends queries. The gate process counts; Core adds minutes, hours and days. Single entries are not kept. Paths with parts that look like secrets are covered.

## Addresses that lead to releases

**DEP knows, DOM asks.** Where visitors of an environment go stands only in the records of DEP. DOM remembers what `Lead` has brought to the web server, because DEP changes its answer before it calls: another exchange in between must not switch early, without the proof. That memory goes with the last address and with a restart; then `ServedBy` counts. While a first address is being connected, DEP may switch and find no address to lead. So DOM asks once more after its record and corrects the web server.

**A switch** is an ordinary exchange. What was measured on each web server (Ubuntu 24.04 in a virtual machine):

| | nginx 1.24 | Caddy 2.6.2 | Apache 2.4.58 |
|---|---|---|---|
| New requests during a switch | none lost | none lost, but a new connection can be reset, and 2.11.9 loses about one or two in a thousand under load (`releases.md`, known gaps) | none lost on new connections; on a kept one a request can fail |
| Open WebSocket | goes on with the former process | closed at each reload, also one for another address | goes on with the former process |
| Trial | by cookie `nova_way`; the first request by a hash of address and browser | by cookie `nova_way`, weights by repeated targets | by cookie `nova_way` |
| Numbers | yes, with the port that answered | yes, the same | no |
| People pass a notice, protection | yes | yes | no |

**A visitor of a trial stays on one side**, because two versions of an application rarely understand each other's pages. The cookie holds no name, only the side. Weights are shares of visitors in nginx and Caddy. Apache gives each request without a cookie to the side that is behind in requests, so visitors who stay move the share: 9 to 1 became about 97 to 3. A browser without cookies is not kept on a side by Caddy and Apache.

**Static releases** lie in the home folder of an account, which is closed to web servers (0750 on Ubuntu). NOVA does not open it: whoever may pass through a home can read every file in it that is open to all. So the helper keeps a copy of each static release that is shown, in `/var/lib/nova-sites` (root, not listable), and puts this folder into the settings of the web server; the state and Core only know the folder in the home. Only `<home>/.local/share/nova/releases/<application>/<release>` is permitted, by the form of the path in Core (`Rules.Homes`) and again in the helper, which also follows the real path. Into the copy come ordinary files that belong to the owner of the home; links and hidden names (except `/.well-known`) are left out, and a file of somebody else refuses the whole release. So also a Caddy that was here before NOVA shows static releases. The copy is made before the exchange, is complete on the disk before a state names it, and is deleted when none of the kept states names it any more. It stays when NOVA is removed, as long as addresses show it. The price is the space for one more copy of what is live. Code: `internal/helper/entrance/publish.go`.
Pages and all else are asked for again each time (`no-cache`); files below `Assets` or with a fingerprint in the name stay a year (`immutable`). A fingerprint is eight or more digits and letters a to f, both among them. If such a file is missing the answer is 404, never the start page, which browsers would keep under its name for a year. Names with a dot in front are never shown. Files that were compressed in advance are not used: nginx has that only as an optional part, and Apache needs rules for each type of file.

**Maintenance** is a page of the web server itself, so it needs neither the application nor NOVA. 503 with `Retry-After`, as JSON for programs that ask for it and not for a page. `People` lets those through who are signed in and may see the project. nginx and Caddy ask the gate, and if it does not answer everybody gets the notice. That is not possible with Apache, at addresses with a password (nobody knows who that is), and as long as nobody has used NOVA in a browser, because the place to sign in is not known; `NoPass` names these addresses, and visitors and people get the notice there.

**Messages of a code host** can come in at an address of an application if NOVA itself is only reachable through a tunnel. The gate reads them and calls exactly one public action of Core. It answers before Core does, so neither the answer nor its time tells whether an id exists.

**The last word.** Nobody can be asked about a deleted application, so what `Farewell` leaves is written into the address. It is the only case, and people can only replace it.

## When the web server or NOVA goes

- **The web server was removed or installed anew by hand.** The helper compares its note with what is there: is the unit known, and does the web server still read NOVA's folder? If not, NOVA no longer counts it as its own. A web server that NOVA installed is forgotten and a new one can be installed or joined; Core sends the addresses again. If only NOVA's line is missing, joining writes the line again. Files that were taken over are never thrown away (`DOM-GONE`).
- **NOVA goes, Caddy stays.** NOVA puts its present certificates into Caddy's own storage and only then lets Caddy manage them. Without that, every address would show an error until Caddy has a new certificate, and would stay so where no authority answers. If the storage is in a place NOVA does not know, Caddy keeps reading NOVA's files and the removal says until when they last.
- **NOVA goes and no address is there.** The line in a web server that was here before is taken out, and `/etc/nova-entrance` is removed with the data.
- **Early exchange.** An authority may ask for one (renewal information), but never sooner than a day (or a third of the lifetime) after the certificate was issued. Otherwise wrong advice would order one certificate after the other.
