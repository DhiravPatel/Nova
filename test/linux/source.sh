#!/bin/sh
# Makes the package source that web/e2e-real/upd.spec.ts serves on the test
# server: the package that is installed there, a good version after it built
# from this tree, and the signed list that names both.
#   test/linux/source.sh OUT KEYS PACKAGE ARCH
# KEYS is the folder with the throw-away keys of versions.sh, PACKAGE the file
# of version 0.1.0. Afterwards: NOVA_SOURCE=OUT for the trial.
set -eu
out=$1 keys=$2 package=$3 arch=$4
export SOURCE_DATE_EPOCH="${SOURCE_DATE_EPOCH:-$(($(date +%s) - 86400))}"
pool="$out/deb/pool"
mkdir -p "$pool" "$out/lists"
cp "$package" "$pool/nova-desktop_0.1.0_$arch.deb"
go run ./tools/release package -version 0.2.0 -arch "$arch" -format deb -out "$pool" \
  -repository http://127.0.0.1:8099 -versions-key "$keys/versions.pub" -notices-key "$keys/notices.pub"
now=$(date -u +%Y-%m-%dT%H:%M:%SZ)
one='"channel":"stable","date":"'$now'","share":100,"from":"0.1.0","notes":[{"kind":"fixed","text":"A trial."}]'
printf '{"versions":[{"version":"0.1.0",%s},{"version":"0.2.0",%s}]}' "$one" "$one" > "$out/draft.json"
go run ./tools/release sign -kind versions -key "$keys/versions.key" -in "$out/draft.json" -packages "$pool" -out "$out/lists/versions.json"
printf '{"notices":[]}' > "$out/draft.json"
go run ./tools/release sign -kind notices -key "$keys/notices.key" -in "$out/draft.json" -out "$out/lists/notices.json"
rm "$out/draft.json"
