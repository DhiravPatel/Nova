title: Updates and health of NOVA
app: updates
module: UPD
words: version, upgrade, new version, rollback, broken, support, channel, safe mode, diagnostics

[Updates](app:updates) keeps NOVA itself current and shows whether all its parts work. Software of the system is in [Packages](app:packages).

? How do I update NOVA?

Open [Check for a new version](do:updates/check) and read what changes. The records are copied first. Terminals, containers and projects keep running.

? How do I go back to the version before?

Choose the version under **Earlier versions**. They are kept for 30 days. On the console of the server, `nova update --back` does the same.

? What can I do when NOVA behaves strangely?

Look at [the health of NOVA](do:updates/health). If a part does not answer, start it again there. On the server, `sudo nova safe-mode` starts NOVA only with its most important parts, and `sudo nova repair` puts back damaged files.

## Facts for support

**Collect facts** makes a readable text about NOVA on this server. Names, addresses and paths are replaced by marks and secrets are removed. You read it before it is stored, and nothing is sent by itself.
