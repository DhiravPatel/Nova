title: Security of the server
app: security
module: SEC
words: firewall, ssh, attack, hacked, ufw, fail2ban, key, vulnerability, cve, port, harden

[Security](app:security) shows what is open, who signs in and what to improve first.

? What should I do first to protect the server?

Open [the security score](do:security/score). The points under **Do these first** help the most. Each names its next step.

? How do I close a port?

Open [the firewall](do:security/firewall), choose the door and who may get in. The rule counts at once. Confirm it from a new connection, otherwise the old state returns by itself.

? Can I lock myself out?

Changes to the firewall and to SSH have a timer. Without your confirmation from a new connection, the old settings return. Connections that are already open prove nothing.

? Somebody tries to sign in all the time. Is that bad?

Robots knock on every server every few seconds. Who fails too often is kept out for {value:sec.length-of-a-block}. Keys instead of passwords for SSH help much more.

? How do I see whether somebody else was here?

Open [all sign-ins](do:security/signins). Marks show what is new for an account, such as a new place or a new key. If it was not you, choose **It was not me**.

## The view from outside

From inside, everything always looks closed. [Look at the server from outside](do:security/outside) gives you a command for another computer that shows what the internet really reaches.
