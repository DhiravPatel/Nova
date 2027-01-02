title: Services and restarts
app: services
module: SVC
words: systemd, systemctl, daemon, unit, restart, reboot, shutdown, nginx, autostart, timer
view: normal

A service is a program that runs in the background and can start with the server. [Services](app:services) shows them in plain words.

? How do I restart a service?

Choose the service, then **Restart**. Whoever uses it is interrupted for a moment. Known settings are tested first.

? Why did my service stop?

Open [failed services](do:services/failed) and choose it. **Overview** names the likely cause, and **Log** shows the last lines.

? How do I let my program run all the time?

Use [Turn a program into a service](do:services/new). NOVA tries it for ten seconds first.

? How do I restart the whole server?

Use [Restart or switch off the server](do:services/power). You see what is running and who is signed in. After switching off, only the console of your provider can switch the server on again.

## Services that NOVA protects

Some services are the way to this server, such as SSH. They restart only with a safety timer: without your confirmation from a new connection, the old state returns.
