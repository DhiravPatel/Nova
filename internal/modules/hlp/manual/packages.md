title: System software and updates
app: packages
module: PKG
words: apt, dnf, install, upgrade, security update, kernel, reboot, repository, ppa
view: normal

[Packages](app:packages) looks after the software of the operating system. NOVA itself is updated in [Updates](app:updates).

? How do I install security updates?

Open [system updates](do:packages/updates). Security comes first. Before anything changes, you see which packages change and what is interrupted.

? Does the server have to restart after an update?

Only some updates need it, mostly those of the kernel. [What needs a restart](do:packages/restarts) names them. NOVA does not restart the server by itself.

? How do I install a program?

Use [Install software](do:packages/install) and search by name, purpose or command. Software comes only from the sources that are set up here.

## Automatic updates

The mechanism of the system installs them, also when NOVA does not run. You switch them on under **Automatic**.
