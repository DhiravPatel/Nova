# Changing disks (STO-03, 05, 06, 08)

**Identity, not name.** The interface sends the name, the size and a `mark` of what it showed. The helper reads the devices again and computes the mark again. Another disk under the same name, or new content, gives another mark and is refused. The judged device is then held open, so it cannot be exchanged between the check and the work.

**Empty is proven at the last moment.** Content is read from the device itself directly before formatting. What is not known counts as not empty. A disk from a storage network is refused, because other servers may use it.

**The table of mounts.** The new table is first a file below `/run`. `findmnt --verify` tests it, and the disk is really mounted with it. Only then does it take the place of `/etc/fstab` in one step, provided nobody changed that file meanwhile. The one before stays as `fstab.before` in the state folder. Entries use the UUID and `nofail`, so the server also starts without the disk. A table that was already wrong is not a reason to refuse, as long as it was not NOVA that made it wrong.

**Enlarging** goes from the outside to the inside: partition, volume, file system. The size afterwards is measured, not computed. "A part of it" needs a partition or a volume that can hold back the rest; without one the answer is "This space can only be used as a whole." Making smaller is explained, not offered.

**Cleaning runs as the person, not as root.** The specification names the helper for STO-03, but its closed list has no action for removing files of others. So the worker removes what belongs to the person's account. Package caches are shown with their command. An action "empty the package cache" (fixed, without input) would close this gap and needs a decision, because the list is closed.

**Docker is cleaned by Containers.** Disks asks `clean.look` only for the sizes, because only that module knows which images a release still needs.

**Volumes in Files** are a place that opens Containers. Their content belongs to root and is read through the engine, so the worker of Files cannot list it, and two programs for the same task would differ.

**Locked memory.** LVM asks for it before it stops a volume for a moment. Without it, it could wait for a program page on the disk that it has just stopped. The limit is 64 MB instead of the right to lock any amount.
