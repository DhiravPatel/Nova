# Network (NET-01 to NET-03)

Only looks and tests; nothing here changes the server. Decisions and limits of the test: `docs/decisions/network.md`. No helper operation.

## State
| Feature | State | Missing |
|---|---|---|
| NET-01 Connections and addresses | complete | whether visitors reach the server over IPv6 is only known once somebody has come that way; from outside it needs a checking point (INS-12) |
| NET-02 Test a connection | complete | – |
| NET-03 Open connections | complete | programs of other accounts show their account and service, not always their name; the address of a visitor behind a protective service is in Domains, Traffic |

On an installed package: not tested, see `web/e2e-real/network.spec.ts`. The limits of time (T07) were not measured on the reference server.

Domains, Databases and Backups lead here with the button `TestConnection` (`web/src/shared/network`, `import { TestConnection } from '@/shared/network'`). It is hidden without `network.diagnose`. Others can use it, or `openApp('network', { tab: 'test', target, port })`.

## Actions
| Action | Feature | Right | Input | Note |
|---|---|---|---|---|
| `network.get` | NET-01 | `network.read` | – | addresses with their use, cards, name servers, hints, and the last `path` |
| `network.path` | NET-01 | `network.read` | – | tries the way out for both families; an answer serves for 10 seconds; `NET-01-E1` if the public address is unknown |
| `network.places` | NET-02 | `network.diagnose` | – | running containers that the person may see |
| `network.test` | NET-02 | `network.diagnose` | `target`, `port`, `from` (`server`, `container`, `project`), `container`, `project` | links `name`, `way`, `door`, `tls`, `service`, each `good`, `note` or `bad` with a reason; `compare` says what differs between the two places |
| `network.test.long` | NET-02 | `network.diagnose` | as above | job: ten minutes, every ten seconds, only the door; one for each person, three on the server |
| `network.talks`, stream `network.talks.watch` | NET-03 | `network.read` | `group` (`project`, `program`, `target`, `door`), `show`, `inner`, `open`, `search` | every two seconds; at most 100 groups; from 5,000 connections on single ones only by search (`NET-03-E1`) |

10 tests a minute and 120 an hour for each person (`NET-MANY`).

Setting: `net.name-for-finding-the-public-address` (`cloud-then-look`, `look`, `off`). With `off` nobody outside is ever asked.

## Operations
Session Worker: `net.facts`, `net.way`, `net.test`, `net.talks`, `net.names`. Broker: `networks.way`, the same test from the network of a container; it starts NOVA's own looker beside it and installs nothing.

## Records
None. Names of strangers are kept in memory for a while.

## Between modules
| Name | Form | Direction |
|---|---|---|
| names role | `Cards`, `Self` | used: cards, private networks, public address |
| `cld` → `Facts()` | method | used: provider, fixed or changing address |
| `ctr` → `Places()` | method, new file `internal/modules/ctr/fornet.go` | used |
| `internal/modules/prv/ports` `Watcher.Look` | package | connections with program and unit; also used by PRV-03 |
| `security.blocks.add` | action | the page offers it for an address from outside |
