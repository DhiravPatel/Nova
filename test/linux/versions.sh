#!/bin/sh
# Builds the versions that the tests of installation and update need, with
# throw-away keys: 0.1.0 and 0.2.0 are good, 0.3.0 never starts, 0.4.0 ends
# after some seconds, 0.5.0 cannot read the records.
#   test/linux/versions.sh OUT ARCH [FORMATS]
set -eu
out=$1 arch=$2 formats=${3:-deb,rpm}
export SOURCE_DATE_EPOCH="${SOURCE_DATE_EPOCH:-$(($(date +%s) - 86400))}"
mkdir -p "$out/packages"
[ -f "$out/keys/versions.key" ] || go run ./tools/release keygen -out "$out/keys"
one() {
  v=$1; shift
  go run ./tools/release package -version "$v" -arch "$arch" -format "$formats" -out "$out/packages" \
    -repository http://127.0.0.1:8099 -versions-key "$out/keys/versions.pub" -notices-key "$out/keys/notices.pub" "$@"
}
broken() {
  printf '{"Replace":{"%s/cmd/nova/zz_broken.go":"%s/test/linux/broken/%s.go.txt"}}' "$PWD" "$PWD" "$2" > "$out/overlay.json"
  one "$1" -overlay "$out/overlay.json"
}
one 0.1.0
one 0.2.0
broken 0.3.0 dead
broken 0.4.0 sick
broken 0.5.0 unreadable

now=$(date -u +%Y-%m-%dT%H:%M:%SZ)
list() { # name versions...
  name=$1; shift
  {
    printf '{"versions":['
    sep=''
    for v in "$@"; do
      printf '%s{"version":"%s","channel":"stable","date":"%s","share":100,"from":"0.1.0","notes":[{"kind":"fixed","text":"A test."}]}' "$sep" "$v" "$now"
      sep=,
    done
    printf ']}'
  } > "$out/$name.draft.json"
  go run ./tools/release sign -kind versions -key "$out/keys/versions.key" -in "$out/$name.draft.json" -packages "$out/packages" -out "$out/$name.json" 2>/dev/null
}
list versions 0.1.0 0.2.0
sleep 1 # its serial number must be higher
list versions-all 0.1.0 0.2.0 0.3.0 0.4.0 0.5.0
printf '{"notices":[{"id":"TEST-1","date":"%s","severity":"critical","title":"A test","text":"Nothing is wrong.","before":"0.2.0","close":["PRV"],"closeName":"Previews"}]}' "$now" > "$out/notices.draft.json"
go run ./tools/release sign -kind notices -key "$out/keys/notices.key" -in "$out/notices.draft.json" -out "$out/notices.json" 2>/dev/null
