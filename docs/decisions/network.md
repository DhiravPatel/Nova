# Testing connections without becoming a tool for attacks

**The test runs without root.** It runs in the Session Worker as the person's own account. A person with a shell on the server could make the same connection, so the test gives no new reach. From a container it runs in a helper container of NOVA in the same network; the image of the person is not used and nothing is installed in it. So NET needs no operation of the privileged helper. Price: without rights for raw packets the delay comes from an ordinary echo socket, where the kernel permits it, and the single stations of the way are not shown.

**Nothing that was read leaves the test.** The answer has a state, a reason, a status number and the facts of the certificate. Contents, headers and greetings are never passed on. Redirects are named and not followed.

**Targets are judged after the name was resolved,** and exactly the judged address is then used, so a name cannot change in between. If one address of a name is forbidden, the whole test is.

| Target | Decision |
|---|---|
| internet, private networks, this server, containers | allowed: this is where people look for faults |
| description service of a provider (169.254.169.254 and the known others, also inside IPv6 forms) | refused, for it gives out keys |
| link-local, groups of receivers, broadcast, 0.0.0.0 | refused |
| NOVA's own ports and the ports of the container engine on this server | refused |

**No scanner.** One call has one target and one port, without ranges or lists; 10 a minute and 120 an hour for each person. What looks like an option (`-x`), has spaces or control characters, or carries access data is refused or cut off; no program is started, so there are no options to inject.
