# Creating, changing and removing containers

Scope: CTR-02, 05, 08, 09, 10, 11, 25.

## A plan with named fields, never a body for the engine
A body can carry settings that nobody looked at. The broker builds the body from the plan, and the guard judges the body that is sent.

## A change copies the old container and adds the differences
An engine knows settings that a plan does not. Building a container only from the plan would lose them without a word. The broker takes the old container's own words, puts the differences in, and lets the guard judge the result.

The new container is created before the old one stops, so a wrong setting interrupts nothing. The old one stays under another name with its restart rule off. Going back exchanges them again and needs no image or registry.

## Volumes are removed by name only
The engine could remove nameless volumes together with a container. NOVA never asks for that. It lists them and removes those that somebody chose.

## Full control of the server cannot be given by a change
Creating is Critical and asks for a fresh identity. Changing is Disrupt and does not. So a change may keep critical rights that were allowed before, but not add them.

## Exceptions of administrators do not open shells
An exception allows a container to run with its rights. A shell in it hands these rights to a person. People without administrator rights are therefore refused.

## Folders of a project only if nobody can exchange the way
Between the check and the start of the container, a person could put a link in the place of a folder. New containers of people without administrator rights may use a folder only if every part of its path belongs to root.

## Restarts after a failed check have a limit for most people
A container that restarts without end keeps the server busy. Only administrators may choose that. Core does the restarts, because the engine knows no rule for unhealthy containers.

## A check that runs a command needs the right for a shell
It runs inside again and again with the rights of the program. The same counts for saving the files inside.

## A helper container has the network and the programs, not the files
It helps with images without a shell. Seeing the files would need rights that the guard refuses. It uses one fixed image and goes when the shell ends.

## The key of Docker's packages is part of NOVA
Fetching the key from the same place as the packages would prove nothing. A test compares its fingerprint. If Docker changes its key, NOVA needs an update.

## NOVA removes only an engine that it installed
It noted which packages came. For another engine nobody knows what else needs them. Images, containers and volumes stay in both cases.

## An engine without root is left out
It needs a service and address ranges in the area of an account. The closed list of the helper (chapter 3.5) has no such action.

## Podman needs iptables
Podman calls it for its networks but only recommends the package. Without it the engine runs and no container starts. This was seen in a trial on Ubuntu 24.04.

## Podman is installed from version 5
The broker only looks at an older one (CTR-01-E2), so installing it would leave an engine that NOVA cannot use. Ubuntu 24.04 brings 4.9: there only Docker is offered. Debian 13 brings 5.4.
