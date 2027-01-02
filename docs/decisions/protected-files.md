# A protected file is judged by what it is, not by what it is called

The helper `fil` reads and writes single files with full rights (chapter 3.5). Two lists decide: refused files and folders, which
nobody edits here (accounts, keys of the machine, the files of NOVA), and special files, whose new content is tested first
(sudo, SSH, mounts, services).

## What had gone wrong
A root test saved a text for `/etc/sudoers` in which only root had full rights. It expected a refusal. The check said yes, and the
real file of the test machine was overwritten. Nobody could become root there any more.

1. The check compared who has full rights before and after, but it was **skipped if it knew nobody who had them before**. Accounts
   below 1000 do not count as people, and the only administrator of that machine has number 501. So nothing was compared.
2. The test wrote to the real `/etc`, trusting the code that it was testing.

While repairing this, a second weakness was found. The lists compared words of the path. These led past them:
a hard link to a refused file; a special file that a link of the system keeps elsewhere (`/etc/sudoers.d/team` → `/srv/app/team`), which
could be saved there without its test; a folder or a file that is mounted at a second place; a folder that is moved between the check and the writing.

## What counts now
- **sudo:** after the change at least one account that can be used must keep full rights. If nobody would have them, or nobody can be told, the
  answer is no, whatever the state was before. The number of an account plays no part in the refusal.
- **Opening:** folder by folder without following links (`safefs`, `openat2`), and `..` is not accepted in a path. From then on the opened folder counts, not its name.
- **Place** (`alias.go`): the kernel is asked where the opened folder really is. This place, every other place at which it is mounted
  (`/proc/self/mountinfo`), and the folders above it, compared by device and number with the refused ones, all have to be allowed.
- **Identity:** the opened file is compared by device and number with each refused and each special file. This finds hard links and mounts of a single file.
- A special file under another name is refused, and the answer names the right place. If a link of the system leads to it, it may be edited there, and the same test runs as for the official name.
- If the kernel does not say where something is mounted, the answer is no (`FIL-PLACE-UNKNOWN`).
- The place is judged before opening, with the opened file, and again directly before the new file takes its place. The new file is made and renamed in the opened folder,
  so somebody who exchanges folders meanwhile only changes what happens to their own files.
- Owner and mode: folders of the system are refused under every name they are mounted at.

## What this cannot see
Files that the settings of sudo or SSH include from any other place (`@include /srv/x`). They are ordinary protected files: full rights are needed for them, a copy
is kept, but their content is not tested.

## Tests with root
A root test never reaches the real system, also if the code under test is wrong. `internal/helper/alone` starts the test again in mount and network
namespaces of its own: `/etc` is a copy, `/home`, `/root`, `/tmp` and `/var/mail` are empty, the rest can only be read. It proves this before the test begins, and ends the
test if it cannot. Only `/run` is shared, because the programs of the system are asked there. Tests whose helper takes a root folder use a copy below a temporary folder.

Proof: `internal/helper/fil/{alias,alias_linux,sudoers,fil,fil_linux}_test.go`. `TestFIL13_AnAttackerExchangesWhileRootWrites` exchanges folders and links tens of thousands of times while root writes.
With the old comparison of words, or with the old condition for sudo, the tests fail.
