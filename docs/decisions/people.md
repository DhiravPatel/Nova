# People: one sentence for each right, one place that decides

Scope of this stage: PRM-01, 03, 05, 06, 07, 08, 09, 10, 13 (1.0), beside PRM-02. PRM-04, 11, 12, 14 are 1.x and are not built or shown.

**A right is a sentence.** This person may do this (a role or one permission), on this (a scope, with exceptions), until then, given by somebody for a reason. Rights add up. They are given or ended, never rewritten; the database refuses anything else (`iam_right`), so the history is the table itself.

**One function decides.** `internal/core/rights.go`: `Decide(person, permission, object)`. The kernel asks it before every action, modules ask it as `c.May`, and "Why?" (PRM-10) shows its answer, so an explanation cannot differ from the decision. No rule means no. An exception always wins over the scope that it belongs to, not over another right.

**The input is not believed.** A browser names an object by kind and ID. The module that owns the kind says to which project it belongs (`k.Locate`). What nobody can locate belongs to the whole server.

**A line for every action.** `prm/reach.go` says for each action how a limited person is held back: by the fields of the input, by the action itself, only own things, or only with the right on the whole server. No line means closed for limited people. The tests in `internal/modules/reach_test.go` call every action as a person with every right on project A and with things of project B. The first run found two gaps, which are closed: `domains.find` showed the sites of everybody, and three wishes about backups answered with a different mistake before they checked the right.

**No cache of decisions.** Rights are read together with the session, and the decision is made in memory in a few microseconds (`BenchmarkPRM05_Decide`). So there is nothing that has to be emptied, and an end counts to the second. Open streams share one pointer to the rights of their person; a change exchanges it and asks every open stream again, and a timer does the same at the next end.

**"Everything" means all projects.** The specification gives Developer, Operator and Viewer with this scope the right to see all projects (7.1, 7.2). Before, everybody saw only their own. So that the update shows nobody more than before, it runs once and replaces such a right by one for each project that the person saw, one for the server without its projects, and one for the measurements. Where there was no project, nobody can know what was meant: the right stays, the People app shows it to Administrators until somebody decides, and the audit log has an entry (`prm.upgrade`). People invited later get the scope of the invitation.

**A Guest sees one project** (7.1), always with an end. More is given in addition as a single right. The database refuses a Guest with the whole server. A Guest of before without exactly one project loses all projects and is shown to Administrators.

**Whoever makes a project may work on it.** Otherwise a person with limited rights would lose what they have just made.

**A terminal of an account with full control is beyond every role.** NOVA cannot limit it, so it says so: at the account, before a role is given, in the explanation, and when the person leaves.

**Requests give what was asked for or less** with one click. What only administrators hold, what has no end, and what is wider needs the name of the person and a fresh check. The dialog shows the scope that a yes gives, because not every right can be held for a single thing. Nobody answers their own request.

**Raised rights** belong to one browser and end with its session. They are never passed on: whoever is raised cannot give what they hold only for that time.

**Invitations.** The link holds 256 random bits behind `#`, which browsers do not send to servers; NOVA stores only a digest. Nothing is created before the acceptance. Then the rights of the inviter are checked again, and the person, the first way to sign in and the right are written in one step. A Linux account is made before that step and is not deleted if the step fails; it is locked.

**When somebody leaves**, sessions, streams and rights end in the same step, and with a removal also open requests. The Linux account is locked by an end in 1970, because a locked password alone does not stop SSH with a key. That day is also NOVA's mark: only accounts that carry it are unlocked. No file is deleted. Each module names its own work that is handed over (`k.Works`).

**The helper** has four operations: create, lock and unlock an ordinary account, set its groups. It looks the account up again itself and refuses root, accounts of the system and those of NOVA. It calls two programs (`useradd`, `usermod`) by full path, without a shell. Two people have to read every change (`internal/helper/prm`).

**Always one active Owner.** Triggers in the database refuse to end the last one, whatever Core does (PRM-R4). Ownership changes only when both sides have confirmed.

## Known gaps

- `metrics.read` and `audit.read` exist only for the whole server; measurements and the audit log are not divided by project.
- Invitations are not sent by mail; the inviter passes the link on. A limited key for the tunnel does not come with it.
- A project that was handed over keeps its Linux account, which is locked when its former owner leaves. Whoever takes over sees it and, as a member (PRJ-07), may start and stop it while that account is not locked. Its files cannot be changed under another account (`decisions/together.md`).
- "Stop programs" stops those that belong to no project, also shells and what runs in them; whatever does not listen is ended by force. The others stay and are named. A program that calls itself `nova` or `nova-keeper` in a terminal of NOVA is taken for a part of NOVA and neither named nor stopped; after a farewell in anger, end `nova-worker@<account>.service` by hand or restart the server.
- SSH keys of the person in accounts of others are not found (PRM-09-E3). The page warns if the account had full control.
- The limits for files hold against mistakes and curious people. Under one Linux account, somebody who exchanges links at the right moment can pass them, as in every shell of that account.
- The person on the other side of a request learns the answer in NOVA, not by mail.
