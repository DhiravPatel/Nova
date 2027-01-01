# Stacks
## NOVA reads Compose files itself
`docker compose` is not on every server: it is a separate package, and Podman brings another program. It would also need the socket of the engine, which only the broker holds, and it turns a file into settings by itself. The guard could then judge only the file and not what reaches the engine.

So Core reads the files (`internal/compose`), and the broker creates each container through the same plan and the same guard as any other container. What NOVA does not know in a file is an issue with its line. Nothing is ignored in silence, because a container without an option that somebody wrote down is a different container.

The price: building together with a stack and files beside the Compose file are refused for now, and new words of Compose have to be added by hand.

## Three states
The text, the last version that was carried out, and what runs. Each container carries a seal (`app.nova.stack`): a keyed fingerprint of its settings. If the seal differs from that of the last version, a part has new settings. If the container differs from its own seal, somebody changed it by hand (`CTR-22-E2`), and a person decides. The key keeps a secret from being guessed from the seal; it lies in Secrets with the values of the stack.

Containers that were started in a terminal have no seal. NOVA cannot compare them and creates them anew after a person has agreed. Their volumes keep their names and are used again.

## Limits
- Links to files of the server and single files as mounts are not allowed: whoever may write in a project folder could exchange them after the check.
- A port without an address is published only on this server. Compose opens it to everybody, also past most firewalls. The plan shows it, and `0.0.0.0:` in the file says it on purpose.
- Going back uses the fingerprints of the images of that time, not their names. Data in volumes never go back.
- Volumes stay when a stack is removed.
