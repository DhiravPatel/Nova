# The cloud provider is asked by the sender, and its firewall gets a way back

## Who asks
The description of the machine at 169.254.169.254 hands out keys for the cloud account. Chapter 3.5 would let the privileged helper ask; NOVA lets the **sender** do it. The helper has every right on the server and no network, and answers from outside are untrusted input that root should not read. The sender has neither rights nor records. It reads named fields only, never the path with the keys, and of the start-up data only the *kinds* of secrets leave its memory.

Amazon, Google and Azure are asked in the form that a tricked website cannot use. Hetzner and DigitalOcean only have a simple form. No provider is asked unless the hardware already names it.

## Access data
They go once from the browser through Core into Secrets, and from there with one question to the sender. Records keep the name of the entry. An error of the decoder is replaced, because it could repeat a part of them. They are stored only after a question with them has worked, and only for this machine: a number that differs from the one the machine gives itself is refused, or a mistake would open doors of another server.

Amazon gets a rule text with the ten rights that are used. Hetzner has only tokens for a whole project; the page says so.

CLD-02 (a link with an own screen, rights and an end) belongs to a later release. The link here is the smallest one that CLD-03 needs.

## Changing rules
- The whole list of a group is read, compared with the mark of what the person saw, and written. Somebody else's change in between ends with a refusal and not with lost rules.
- Rules for several doors are never split. The page names them when they keep a door open.
- A group used by other machines is changed only after an explicit yes; an own copy is offered.
- Own addresses that would be shut out end the change before it is sent.
- A change that closes SSH or the door of NOVA returns after three minutes unless somebody came in **after** it: a new SSH sign-in, or a new session from the internet. The timer lies in Core and not in systemd, because root has no access data. If Core or the network of the server is down, the old rules return as soon as both are back; until then the console of the provider is the way in (CLD-10).

Known limit: most providers let open connections go on. A new sign-in over a browser connection that was already open can therefore count as a proof although a new connection would fail. SSH is the better proof, and the page names it first.

## The way in for emergencies
The sheet names where the password is kept and never holds it. Steps are texts of the interface for each provider; whether a password exists, comes from the accounts that the helper reads (SEC-12), and is called unknown if it could not be read.
