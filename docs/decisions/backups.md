# Backups: how copies are made, kept and brought back

Core decides (`internal/modules/bkp/plans`), the worker of each account reads and writes its files (`internal/worker/bkp`), `internal/vault` packs and
encrypts, `internal/carry` brings objects to a target.

## Who does what

| Part | Can | Cannot |
|---|---|---|
| Core | encrypt, know the key and the lists | reach the network, write outside of its folder |
| Worker of an account | read and write files with the rights of this account | see keys or targets |
| Sender | reach object storage and SFTP servers | read what it carries, see files |
| Privileged helper | write below `nova-copies` of a disk or share | read what it carries, write anywhere else for this |

So whoever takes over the part with contact to the internet finds only encrypted objects.

## A copy

- The worker reads a file only through folders it has opened itself, without following links. A file that changes meanwhile is read again and marked if it
  does not become quiet.
- A database of SQLite in use is copied by SQLite itself, page by page. Its content is the same, the bytes of its header are not.
- Content is cut into pieces where the content says so, so a small change in a large file costs little. Equal pieces are stored once.
- Order at the target: contents, index, then the copy. A run that breaks off leaves nothing that looks like a copy.
- If a target does not answer, the copy waits on the server and is sent later. If one of several targets has it, the copy counts, and the plan says what is missing.

- Which piece lies where is noted on the server (`copies-index.db`) only to save time. If this file is lost, damaged or older than the target, NOVA reads the
  index of the target again by itself. It cleans a target only after it could read the list of every copy there.

## When a plan is called healthy

Only if the last copy is good, no older than the rule allows, and its last test restore succeeded (BKP-R1). A test fetches from the target, not from the
server, opens databases and counts rows. After any damage all pieces of a target are checked, not only those that were noticed.

A copy that differs strongly from the ones before (many files changed or gone, contents that suddenly cannot be packed) is reported as unusual, and the
copies before it are protected until somebody has looked.

## The key

Twelve words open the key, optionally with a password. The closed key lies at every target, the words nowhere: they are kept only until some of them were
typed in, and are then deleted. Whoever loses them can make a new key as long as the server lives. A lost server and lost words together mean that the
copies cannot be opened by anyone. The interface says this before it shows the words.

NOVA's own records are part of a copy together with the master key of the server, closed like everything else.

## Bringing back

- Everything is first written into a hidden folder on the same disk and then moved. A stop or a full disk changes nothing.
- What was there is set aside in the trash and stays for seven days, whatever the rules of the trash say. "Undo" brings it back.
- A project can come back beside the present one or in its place. Its own programs are stopped for this and started again.
- Secrets: the present values count. Values of the copy are used only if the person asks for it or if there are no present ones.

## A lost server

Tried on an installed package (`web/e2e-real/backups.spec.ts`), each from a fresh installation:
1. Interface: add the target, enter the twelve words, choose projects. Once for each target.
2. NOVA's own records: with `nova-copies` on the console, see `docs/operations/backup.md`.

A guided way for a whole server is BKP-10 and belongs to a later release.

## Limits, said openly

- Owner, group, access lists, extended attributes and hard links are not restored; files belong to the account that restores.
- There is no snapshot of the disk: files of one moment may be seconds apart. Databases other than SQLite come with DBS.
- An attacker with full rights on the server can delete copies at a target whose access data allow deleting. The page rates every target for this case;
  object storage with a lock, or a server that takes copies away itself, is the answer.
- A share that hangs blocks the operation of the helper that uses it, not the others.
- The speed shown for reading from a folder is too high, because the system answers from memory.

## Tried and not tried

Tried on Ubuntu 24.04 arm64: object storage (Versity S3 Gateway over TLS), OpenSSH 9.6 with a password, an ext4 disk. 83 MB went to all three in 3.8 s, a second
run without changes took 0.3 s. Not tried: storage of a real provider, locks of objects at one, NFS, SMB, btrfs, disks larger than the test.
