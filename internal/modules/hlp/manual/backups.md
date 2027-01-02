title: Backups and how to restore them
app: backups
module: BKP
words: restore, copy, recover, disaster, archive, s3, encryption, twelve words, snapshot

A backup plan says what is copied, where to and when. Everything is encrypted before it leaves this server. Open it with [Backups](app:backups).

? How do I set up a backup?

Choose [Create a backup plan](do:backups/plan). There are three steps: a place for the copies, a key, and a plan. The first copy begins at once, and a restore test follows.

? How do I restore a file?

Open [Restore from a backup](do:backups/restore), choose a copy, find the file under **Files in the copy** and choose **Restore**. You can put it beside the present file, so nothing is overwritten.

? What happens if I lose the twelve words?

The words open all copies. If this server is lost and the words are, too, the copies cannot be opened. Nobody can help then, not even the makers of NOVA. Keep the words outside of this server.

## Is my backup good?

- **Healthy** means that a restore test has succeeded.
- **Not proven yet** means that nobody knows whether the copies work.
- **Needs attention** names what is wrong and what to do.

NOVA restores a copy for a trial, compares every file and opens the databases. How often a new plan does this: {value:bkp.restore-tests}. **Test now** does it at once.

## What is not in a backup

Volumes of containers are not copied by themselves. The copies of NOVA’s own records on this server help against mistakes, but not if the whole machine is lost.
