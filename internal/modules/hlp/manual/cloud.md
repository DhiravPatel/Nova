title: The machine at your cloud provider
app: cloud
module: CLD
words: aws, ec2, google, azure, hetzner, digitalocean, security group, firewall, rescue, console

[Cloud](app:cloud) shows what your provider says about this machine, and the firewall that lies in front of it.

? Why can nobody reach my port although the firewall of the server is open?

Two firewalls are on the way: the one of this server and the one of your provider. Both have to let visitors in. Open [Check the provider's firewall](do:cloud/firewall) to see them beside each other.

? Do I have to link my provider account?

No. Without a link NOVA cannot see or change the firewall of the provider, and shows instructions for its console instead. With a link, NOVA uses the access for the firewall and the setting for the cloud identity, and for nothing else.

? What can I do when SSH and NOVA do not answer any more?

Only the provider can still reach the machine then. Prepare this with [a way in for emergencies](do:cloud/rescue) and print the page, because then the server cannot show it to you.

## Changes that could lock you out

If a change closes a way in and nobody comes in again within three minutes, the old rules return.
