title: Domains, certificates and routes
app: domains
module: DOM
words: dns, https, ssl, tls, certificate, nginx, caddy, reverse proxy, redirect, www, subdomain, a record, wildcard

An address leads visitors to an application on this server. [Domains](app:domains) looks after the name, the certificate and the way.

? How do I connect a domain?

Choose [Connect a domain](do:domains/connect), enter the name and say where it leads. NOVA shows the DNS record that belongs to it. Enter that record at the provider of your domain; NOVA waits for it and then goes on by itself.

? Why does my domain not lead here yet?

Open the address and look at **DNS**. If the responsible name servers already give the right answer, only patience is needed. If they give a wrong one, correct the record that is shown there.

? How do I get a certificate for https?

NOVA gets it by itself as soon as the name leads here, and renews it in good time. If that fails, the overview of the address names the reason.

? Can I connect a wildcard for all subdomains?

No. Connect every name by itself; each one gets its own certificate. A wildcard record at the provider of your domain is fine, because then all names lead here already.

? How do I put a password in front of an application?

Open the address, then **Protection**. Strangers then never reach the application, even if it has a security hole.

## Routes and redirects

A route says which part of the address leads where. The longest matching path wins. Begin with a **Temporary** redirect, because browsers remember a permanent one for a very long time.

## Another web server is already here

NOVA changes nothing by itself. Open [Found](do:domains/found) to see its addresses, and take over single ones if you want.
