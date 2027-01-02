# Shared previews: one public name, one way through the gate

**No port is opened** (PRV-R4). A shared preview uses the web server that is there: an address of Domains leads to the Front Door, the Front Door recognises the one name and hands the request to the Preview Gate over a socket. Nothing of the desktop ever answers at that name.

**One name for all previews**, not one for each. A name for each would need a wildcard record and certificate. Price: two shared previews have the same origin. The gate therefore empties cookies and storage (`Clear-Site-Data`) before a browser sees another preview than before, and a browser can have one shared preview open at a time.

**The name lies beside the one of NOVA.** NOVA's session cookie has no `__Host-` in front, so a page below, above or at the name of NOVA could plant one. Core refuses such a name, compares it with all of NOVA's ways (not only with the one the person uses now), and stops serving it if NOVA gets a clashing name later. The Front Door checks the same once more by itself.

**The secret of the link stands behind `#`.** Browsers keep this part to themselves, so it is in no log, and the robots of a chat that fetch the page for a little picture neither see the application nor count as visitors. The visitor presses a button; the secret then goes in a form to the gate, and the browser gets a cookie with `__Host-`, which no neighbour of the domain can set. Price: the link needs scripts.

**What ends a share:** the time; the person; ten minutes without the program (a restart is no end); another account or program at the port, at once; the loss of the right or the account of whoever shared it. The gate asks Core every second, so live connections end too.

**Only look** lets through GET, HEAD and OPTIONS without an upgrade, and takes away the fields by which some frameworks read another method. An application that changes something on GET can still be changed. The dialog says what is blocked and promises no more.

**25 browsers for each share.** One more is turned away, and whoever shared it sees how many were. A browser that comes again does not count twice while its cookie is known.

**What the first look can tell:** it reads one page over the inner address and answers only "asks for a sign-in", "shows its insides" and "uses a database now". It can miss all three, so the texts say "seems".

**Members** sign in to NOVA as always and get an address that works once for 30 seconds. Their look ends with their session. "Members" are all people with an account, also those with rights on single projects.
