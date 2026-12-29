# Contributing

NOVA is in its Alpha stage. Ask in an issue before a larger change, so that no work is lost.

## Before you begin

- The specification (`NOVA Production Specification.md`) says what is built, [docs/CONTRACT.md](docs/CONTRACT.md) says how. Where they disagree with an idea, change them first.
- You need Go (version in `go.mod`) and Node 24. `make dev` runs all parts without root; most real actions need a Linux machine with systemd.

## Rules that are checked

- A test carries the number of its check, for example `TestUPD02_T01_…`.
- Texts that people read stand in `en.json` or in the catalogue of errors, never in the code. An error says what happened, what still works and what to do next.
- Only the helper has rights, and only through its closed list of actions. No action takes a command line.
- A new dependency needs a reason in the change. Licences outside of the list in the `Makefile` are refused.
- No secrets, not even for tests. Tests make throw-away keys.

```sh
make vet lint test          # the program
cd web && npm run check     # the interface
make scripts holes licences # scripts, known holes, licences
```

A change to `packaging/`, the Updater or the removal must pass `test/linux/cycle.sh` in a machine you can lose: it installs, updates, breaks an update on purpose, cuts the power and removes.

## Licence of contributions

Contributions are under the licence of the project, AGPL-3.0; interface descriptions are under Apache-2.0. Sign off your commits (`git commit -s`) to confirm that you may contribute them ([Developer Certificate of Origin](https://developercertificate.org)).
