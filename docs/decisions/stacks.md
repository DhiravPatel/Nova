# Stacks
## NOVA reads Compose files itself
`docker compose` is not on every server: it is a separate package, and Podman brings another program. It would also need the socket of the engine, which only the broker holds, and it turns a file into settings by itself. The guard could then judge only the file and not what reaches the engine.

So Core reads the files (`internal/compose`), and the broker creates each container through the same plan and the same guard as any other container. What NOVA does not know in a file is an issue with its line. Nothing is ignored in silence, because a container without an option that somebody wrote down is a different container.

The price: new words of Compose have to be added by hand.

## Three states
The text, the last version that was carried out, and what runs. Each container carries a seal (`app.nova.stack`): a keyed fingerprint of its settings. If the seal differs from that of the last version, a part has new settings. If the container differs from its own seal, somebody changed it by hand (`CTR-22-E2`), and a person decides. The key keeps a secret from being guessed from the seal; it lies in Secrets with the values of the stack.

Containers that were started in a terminal have no seal. NOVA cannot compare them and creates them anew after a person has agreed. Their volumes keep their names and are used again.

## Files and images of a project
What a Compose file names beside itself is read by the worker of the project's account, with the rights of this account and only inside of the project. Core and broker never open such a path: otherwise a link in a project folder would reach files of others. Images with `build` are made from the last commit and not from the working folder, as in the Deployment Center, so that it can be told later what is inside.

The text in NOVA is carried out, and the file in the project is changed only if a person asks for it. It is written after the work and not before, so that a refused text never lands in the project.

## Limits
- Links to files of the server and single files as mounts are not allowed: whoever may write in a project folder could exchange them after the check.
- A port without an address is published only on this server. Compose opens it to everybody, also past most firewalls. The plan shows it, and `0.0.0.0:` in the file says it on purpose.
- Going back uses the fingerprints of the images of that time, not their names. Data in volumes never go back.
- Volumes stay when a stack is removed.

## The guard knows the project of a stack
A stack has a name of its own, and NOVA marks its containers with the identity of the project. Core names this project to the broker (`Owner`), and the guard accepts exactly this mark and the folder of this project. Before, a stack with another name than the folder of its project counted as a claim on a foreign project: administrators were asked, everybody else was refused.
