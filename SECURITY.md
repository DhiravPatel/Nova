# Security

NOVA controls servers, so a hole in it is serious. Please report it privately.

## Reporting a hole

> **PLACEHOLDER, to be filled in by the owner before the first public version:**
> address `security@PLACEHOLDER.invalid`, and the private reports of the code host.
> Until then there is no working contact.

Do not open a public issue. Tell us the version (`nova version`), the system, what an attacker needs, and the steps. Remove passwords and names of servers from logs.

What we aim for once the contact exists: an answer within 2 working days, an assessment within 7, and a correction or a signed security notice for a critical hole as soon as possible. These are aims, not promises: the project is in its Alpha stage.

Good-faith research on your own machines is welcome. Do not test on servers of other people.

## Supported versions

During the Alpha stage only the newest version receives corrections. Every signed list of versions carries the date until which a version is supported; NOVA shows it under Updates.

## How a warning reaches a server

Notices about holes are a small signed list with a key of its own. NOVA compares them with its version and settings, says whether this server is concerned, and can close the affected function until the correction is installed. See [Update](docs/operations/update.md).

## What is not a hole

- Someone with root on the server can do everything, including reading NOVA's records.
- A person linked to a Linux account that may use `sudo` without a password controls the server. NOVA says so in the interface.
- A terminal has exactly the rights of the Linux account behind it.
