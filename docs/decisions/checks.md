# Checks of addresses run in the sender, and inner addresses need a separate right

Core has no contact with the network (chapter 2.2), but a check has to open connections (MON-13). Three roles came into question. The names role speaks only DNS to fixed servers and would need the whole way out; a worker runs as a person and would end with that person's rights; the sender already opens connections to addresses that a person chose, runs without rights, knows no records and is started by its socket. So `check.ask` is an operation of `nova sender` (`internal/modules/mon/ask`). Core hands over one question and gets back numbers and one reason from a fixed list. Nothing of the answer, neither text nor header nor address, leaves the sender, so a check cannot be used to read a page.

A check can still tell whether a door answers, and that is a way to look around inside. Therefore:

- Every address is judged at the moment of connecting, after the name was resolved, and again for each redirection. A name that changes its answer between two questions gains nothing.
- Without "inner", private networks and this machine are refused, except ports 80 and 443 of this machine's own public addresses, which everybody can ask anyway. What is refused gives the same reason whether something is there or not.
- "Inner" needs the right `server.settings` for the whole server. It is asked again at every run: a person who loses the right leaves a check that says so and no longer asks.
- The description service of cloud providers is refused always, also with "inner".
- A person may try 20 questions in a minute; there are at most 100 checks, and 8 questions run at once.

Not being able to ask is a gap and never a failure: if the sender or the server's own network does not work, the time is shown as unknown and does not count against the availability. A check from this server cannot see that the server itself is gone. Other servers and places outside are not offered, because nothing of that exists yet; the sign of life (ALR-09) covers the case.

# The sign of life needs a place outside

A server that has failed cannot say so. NOVA sends a small message (`{"nova":"alive",…}`, without name, address or projects) to an address that a person enters, and that place has to raise the alarm. NOVA does not bring such a place and says so in the interface. The setup counts as proven only after NOVA was silent on purpose and a person has confirmed the alarm. The address is sealed, because whoever knows it could send signs in place of the server. It must use https and must not be an inner address.
