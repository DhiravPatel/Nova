title: How you reach NOVA
app: welcome
module: INS
words: tunnel, ssh, domain, private network, tailscale, wireguard, public, open page, 443, aws, google cloud, azure, hetzner, digitalocean

NOVA cannot be seen from the internet after the installation. Your own SSH connection carries the page to your computer. You choose another way under [How you reach NOVA](do:welcome/connection).

- **SSH tunnel** always works, and nothing in NOVA can close it.
- **Private network** opens NOVA only for machines in it.
- **Own domain** gives NOVA a name such as nova.example.com and a trusted certificate.
- **Bare IP address** works until you have a name. Everybody then signs in with a password and an authenticator app.

? How do I open NOVA through the tunnel?

Open [the tunnel](do:welcome/connection), copy the command and run it on your computer. Leave the window open, then open the address that stands below it.

? What do I have to open at my cloud provider?

For the tunnel, only the port of SSH. For an own domain also ports 80 and 443. [Check the provider's firewall](do:cloud/firewall) shows how this is done at Amazon, Google, Microsoft, Hetzner and DigitalOcean.

? Can I lock myself out when I change the way?

The present way stays open until you have signed in through the new one and confirmed it there. If nobody confirms, the new address closes by itself.
