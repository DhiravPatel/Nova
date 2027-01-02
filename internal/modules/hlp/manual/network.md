title: Network and connections
app: network
module: NET
words: ip address, ping, dns, traceroute, timeout, refused, port, ipv6, unreachable
view: normal

[Network](app:network) shows the addresses of this server and finds out where a connection breaks.

? Why can my server not reach another one?

Open [Test a connection](do:network/test) and enter the name and the port. Each link is tested by itself, and the first one that fails is explained.

? What is the difference between refused and no answer?

Refused means that the machine answered and nothing listens at this port. No answer means that something swallows the request, usually a firewall.

? What is the public address of my server?

[The addresses of this server](do:network/addresses) shows it, and says whether it may change at the next stop of the machine.

## Who talks with whom

[Open connections](do:network/talks) lists every connection with its program and project.
