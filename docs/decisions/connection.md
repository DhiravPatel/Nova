# How the browser reaches NOVA

## The problem
The person changes the very connection that they are using. An open page does not prove that the new way works, and a wrong
firewall rule, name or list could lock everybody out. At the same time each new way makes the sign-in page visible to more people.

## The decisions
1. **The inner address never closes.** `127.0.0.1:8443`, where the SSH tunnel ends, is not in the list of ways, and no action can
   close it. Every other way is opened *beside* it.
2. **Two minutes, kept by the Front Door itself.** An unconfirmed way carries its remaining time (`ways.Way.Left`). The Front Door
   drops it when that is over, even if Core is away. Core withdraws it too, and after a restart before it gives the list out.
3. **The proof is a wish from the new address.** `ins.reach.confirm` counts only if the signed-in browser came over the new host,
   port and certificate, and from an allowed address. Opening the page does not count. It decides between two explanations only.
4. **Trying starts when a person presses a button**, not when the certificate arrives. Records of a domain can take hours, and two
   minutes that nobody is watching would always fail.
5. **The certificate is there before the way is open**, and an expired one closes it until there is a new one.
6. **Who may connect is decided in the Front Door**, not in the web server. Others get the same 404 as at any empty server. So one
   place decides for nginx, Caddy and Apache alike. What a service in front says about the visitor counts only if the connection
   comes from its networks.
7. **The web server holds the public port.** NOVA's address is an address of the app Domains with the target `door`: one engine for
   certificates, one port, one list of problems. Only the connection settings change it. The web server speaks with the Front Door
   over `/run/nova-door/door.sock`; the Front Door looks at the account of the caller, because any program could otherwise
   claim to be a visitor from anywhere.
8. **A bare address gets port 443 only if no website is there.** A browser sends no name with a number, so the web server could not
   tell NOVA and a website apart.
9. **The private network has a part of its own** (`nova-private.service`), which runs only while that way is chosen. It is bound to
   the card (`SO_BINDTODEVICE`), refuses cards with a public address and visitors who are not private, and systemd refuses them
   once more (`IPAddressAllow`). This is the refusal on every other card that the specification wants from a firewall rule; it also
   holds if no firewall runs. The key of its certificate goes only to this part and never to the one that the internet reaches.
10. **The own authority can only sign for one name and for private addresses** (critical name constraints). Somebody who steals it
    cannot pretend to be a bank on the devices that trust it.
11. **An earlier public address stays open while people are missing** (IAM-16), until all have registered or the Owner closes it.
12. **A new public number is followed without a trial.** Nobody answers at the old one any more. Two looks in a row must agree.

## What follows
- Going back to the tunnel from the address that would close needs other typed words.
- Through the tunnel, NOVA sees no address of the person. It compares the list with the computers that are connected by SSH now;
  if it knows none, it cannot warn.
- Whether an address is reserved at Amazon, Google or Microsoft cannot be seen without the link to the provider, so the person says so.

## The session cookie carries `__Host-`

On every encrypted way the cookie is called `__Host-nova_session` (and `__Host-nova_device`). A browser accepts such a name only from exactly this address, with `Secure` and for the whole address, so another name of the same domain can neither plant nor replace a session. On `http://localhost` through the tunnel the names stay without it, because the prefix demands `Secure`.

An update signs nobody out: a session from before keeps its old cookie until it ends. The Front Door marks it (`Meta.OldCookie`), and the records know which sessions are from before (`iam_session.prefixed = 0`). A newer session is never taken from the old name, so the old name opens no way to plant one. If both are there, only the one with the prefix counts. Price: after going back to a version from before the prefix, people on encrypted ways sign in once more.
