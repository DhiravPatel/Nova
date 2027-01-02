# How NOVA looks after itself

Scope: UPD-03, 05, 06, 07, 10 and INS-15.

## Going back keeps the present records if the old program can read them
The stored program itself decides: it opens a copy of the present records and counts them. A comparison of version numbers would only guess. The copy is thrown away, so a failed trial changes nothing.

The exchange is the one of UPD-02, with the same watching and the same way back.

## Restarting a part is the existing action for services
The closed list of the helper (chapter 3.5) has no "restart a part of NOVA". It has "Start, stop, restart or reload a service". `nova.restart-part` is that action with a fixed field for four units of NOVA that are not vital, and uses `try-restart`, so it never starts what somebody stopped. Core, the page and the helper are left to systemd, because a helper that restarts itself loses its record.

## The browser compares, the console repairs
Repairing replaces programs that run as root. If NOVA is damaged, a sign-in through that NOVA is no proof. So the writing half needs root on the server.

The install record can name damage, but not say what the right content is. Files therefore come from the package of this version: the stored one, a signed download or a file of the person. The checksum of the record decides in every case.

## Safe mode is a mark of root
`/var/lib/nova/safe-mode.json` belongs to root. Core can only write a mark of its own, for the automatic start, and that one can only leave modules out. Somebody who controls Core cannot end a safe mode that root began.

While an update is watched, failed starts are the sign for the updater to return. Safe mode would make a broken version look healthy, so it stays away.

## Parts that sleep stay asleep
Asking them every minute would keep them in memory. They are asked every 30 minutes, with a forged ticket: the refusal proves that the part works and checks.
Sender, data and names take no ticket, because they serve Core alone. They are asked for a wish that does not exist, and their refusal is the answer.

## Support facts replace too much rather than too little
Known names, everything that looks like an address, and every path become marks. A readable line that lost a word is better than a name that got out. The stored text is made from what Core kept, never from what the browser sends back; the browser can only take away.
