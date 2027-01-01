# Environments, calendar, trash and weaknesses of languages

Continues *Languages* in `projects-run.md`.

**The worker removes versions, not the helper.** The feature page names the helper. Versions lie in the home folder of the person, so their own rights are enough, and the closed list of the helper stays as it is. The price: each person cleans up their own versions.

**The environment is made without `ensurepip`.** It starts pip for half the time of the whole creation. NOVA lets Python make the empty environment and unpacks the pip that ships with that Python. If there is none, the usual way is taken.

**The place is kept out of version control from inside.** A `.gitignore` in the environment needs no change to a file of the project. Python does the same since 3.13.

**The calendar ships apart from the list of downloads.** A date may change without a new download. Two ways bring a new one: the official lists of the projects themselves, loaded with TLS by the worker, or a file. A file of NOVA is signed like the notices, with a kind of its own, so neither list can pass as the other. The official files carry no signature; only somebody with `server.settings` can bring them in. Data that know fewer versions or are older than the present ones are refused. Nothing loads the calendar by itself: a server that never reaches out on its own is easier to trust than a fresh date, and the page says how old it is.

**Weakness data: OSV, asked by name and version.** A copy of the whole database would tell nobody anything, but npm alone has several hundred megabytes, renewed daily. So names and versions are sent to osv.dev, and the page says so beside the button. Only what somebody has checked once is checked daily. Without an answer the last data stay, with their age.

**Attacks come from the CISA list.** It is public, free, and names weaknesses that are used and not only possible. It is matched by CVE number. Weaknesses without one cannot be matched.

**Seven days of trash only for what cannot be loaded again at once.** Package stores are deleted immediately, because a trash would keep exactly the space that somebody wants back.

**Certain and probable.** Certain: no project, service, schedule, program or start file names it, and the disk says that nobody read it for 30 days. If the disk does not note reading (`noatime`), nothing is called certain. Projects of other accounts cannot use the folder.
