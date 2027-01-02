title: Containers, stacks and images
app: containers
module: CTR
words: docker, podman, compose, image, volume, registry, yaml, network
view: normal

A container is a program with everything it needs, kept apart from the rest of the server. [Containers](app:containers) looks after the ones of Docker and Podman.

? How do I start a container?

Choose [Create a container](do:containers/create), name an image and decide what it may reach. For several containers that belong together, use a stack: a Compose file with a name.

? Why does my container restart again and again?

Open the container and look at **Logs** with **Last start**. The last lines usually name the cause: a missing variable, a wrong setting, or a program that is made for another processor. If memory ran out, **Limits** says so.

? Are my data lost when I remove a container?

What lies in volumes and in folders of the server stays. Files that were written only inside the container are deleted. Its settings are kept for 30 days under [removed containers](do:containers/removed).

? Why does NOVA refuse a setting of my container?

Whoever controls the engine controls this server, so NOVA uses it only through a guard with fixed rules. [The rules for containers](do:containers/guard) say what is refused and why. An administrator can allow single exceptions with a reason.

## Ports

NOVA opens a port only for this server, unless you choose otherwise. For visitors, create an address in [Domains](app:domains) that leads to the port.

## Newer images

How often NOVA looks for newer images: {value:ctr.look-for-newer-images}. It changes a container by itself only if you allow that.
