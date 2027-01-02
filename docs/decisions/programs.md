# Programs: access tokens, the companion and the interface

Scope: IAM-12, API-01, 02, 05, 07, and what going back (UPD-07) means for them.

## A code that is typed, not a link that is followed
The companion could show a link with everything in it. Then a stranger could send such a link, and one careless click would sign in *their* companion. So the person types eight letters, and sees the computer, its address and whether it waits in the same network. The code alone is worth nothing: the token goes only to the one that knows a secret whose digest came with the question.

## A companion is an ordinary token
It can be seen, limited and revoked like any other, and it holds the rights that the person had when they allowed it. It cannot make tokens, so a lost computer leaves nothing behind. People without the right to create tokens can sign a companion in for one day, which is no more than a browser gets.

## Replacing ends the children too
A secret is mostly replaced because it got out. Whoever had it may have made tokens with it. So `replace` ends them like `revoke` does.

## Records of an earlier time learn what was withdrawn
Going back with the records of that time would bring back people who left, revoked tokens, old passwords and closed addresses. Before the earlier version starts, `carry-records` compares both records: whatever does not count any more does not count there either; passwords, passkeys and codes are the present ones; the present Owners are added. Nothing else is added. If this fails, the earlier version does not start and the present one comes back. After an automatic return the same is done, but there the return is more important: a failure is only logged.

An earlier version with a hole that is being attacked starts without any address except the tunnel. The Updater does this itself, so it also holds if Core does not answer.

## Stored packages are checked again
A package lies on the disk for up to 30 days before somebody goes back to it. The checksum from the signed list is kept with it and compared before it is installed. A package that no signed list ever named is not installed.

## The reference is made, not written
The description comes from the registered actions and the Go types. The comparison works on it, and the page shows it, so that there is one truth. *What you just did* lives in the memory of the page, is filtered by the names of the fields before it is kept, and goes with the lock screen.

## Trying with a token does not use the browser's sign-in
The request is sent without cookies. Otherwise a token that lacks a right could look as if it had it.
