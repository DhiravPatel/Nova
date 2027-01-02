# Release keys

Four secrets decide what servers accept. **None of them is ever in the repository, in the CI or on a computer used for daily work.**

| Key | Signs | Who holds it |
|---|---|---|
| Package key (GPG) | the package source for apt and dnf | person A, separate device |
| Versions key (Ed25519) | the list of versions with checksums | person A, separate device |
| Notices key (Ed25519) | warnings about holes, the calendar of the languages, the list of the App store | person B, separate device |
| Recovery copies | all of the above | sealed, two places |

Two people, so that a problem with one key does not silence the other. A warning can close functions but installs nothing.

**Guard the notices key like the versions key.** As the specification asks (runbook 12), each of the two can announce a replacement of the other. This makes a stolen key replaceable, but it also means that whoever holds the notices key could announce a versions key of their own.

The repository has only the *public* values, as variables of the environment `release` on the code host: `NOVA_REPOSITORY`, `NOVA_VERSIONS_KEY`, `NOVA_NOTICES_KEY`.

## First ceremony

On a device without network, started from a fresh system, with both people present:

```sh
go run ./tools/release keygen -out /media/keys     # versions.key/.pub, notices.key/.pub; refuses a folder in the project
export GNUPGHOME=/media/keys/gpg; mkdir -m 700 "$GNUPGHOME"
gpg --quick-gen-key 'NOVA packages' ed25519 sign 2y
gpg --armor --export 'NOVA packages' > /media/keys/packages.asc
sha256sum /media/keys/*.pub /media/keys/packages.asc
```

1. Both people write the checksums down and compare them.
2. Encrypt the secret files, make two copies, seal them, note place and date.
3. Bring only `*.pub` and `packages.asc` to the code host. Compare the checksums again there.
4. Put the checksum of `packages.asc` into `NOVA_KEY_SHA256` of `packaging/install.sh`.

## A release

0. Keep the description of the interface for programs and commit it: `go run ./tools/release interface -version X.Y.Z -keep`. It refuses if something broke since the release before (API-07). The workflow stops at a tag without it.
1. Push the tag `vX.Y.Z`. Two machines build it independently; the workflow stops if the results differ.
2. A person approves the environment `release`. The workflow makes a **draft** with packages, checksums, list of parts (SBOM) and proof of origin. It has no key.
3. On the separate device: build once more with the same `SOURCE_DATE_EPOCH` (time of the commit) and compare with `SHA256SUMS`.
4. Sign the package source and the list, which contains every version still offered:

```sh
tools/release/repo.sh packages source stable KEY-ID
go run ./tools/release sign -kind versions -key versions.key -in versions.draft.json -packages packages -out source/lists/versions.json
```

   If applications of the App store have new versions, sign their list too. It lies at `lists/store.json`. Raise `serial` and `day` in `list.json` first; servers refuse a smaller one. Every application in it has to be tried before (see `docs/v1/app.md`):

```sh
go run ./tools/release sign -kind store -key notices.key -in internal/modules/app/shelf -out source/lists/store.json
```

5. Upload the packages first and the lists last. Begin with a small `share` (percent of servers) and raise it after a day without trouble. A critical correction is not held back by `share`.

Lists expire after 30 days (`-days`). **Sign them anew at least every three weeks, even without a new version**, otherwise servers warn that the list is old. The serial number rises with each signature; servers refuse a smaller one.

## Changing a key

Announce the new public key in the head of a list, as `newVersionsKey` or `newNoticesKey`. A list signed with the old key or with the other key may announce it. Servers store it and accept it *beside* the built-in one. Keep signing with the old key until servers had time to see the announcement (at least 60 days), then switch. Packages built from then on carry the new key; the old one stops being trusted on a server when it installs such a package.

The package key: put the old and the new public key into one `key.asc`, publish that for one release cycle, then sign with the new one.

## A key was stolen

- **Versions or notices key:** servers go on trusting a built-in key until they install a package without it. So: stop publishing, warn through the list with the *other* key and announce a replacement there, then publish a version, signed with the replacement, that no longer contains the stolen key. Mark it `critical`, so that every server is offered it at once.
- **Package key:** revoke it, publish a new one, and tell people to replace `/usr/share/keyrings/nova-desktop.asc` (or `/etc/pki/rpm-gpg/RPM-GPG-KEY-nova-desktop`). The Updater does not trust this key and stays safe.

Compare the packages of the last months with independently built ones. Write down what happened, publicly, as soon as servers are protected.
