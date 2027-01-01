#!/bin/sh
# Runs sandbox_linux_test.go in the Linux machine with the units of the package.
#   internal/builder/testdata/linux.sh [-test.run=…]
# BLD_NODE and BLD_PYTHON name archives (plain tar, bin/ in the root) that lie
# in the machine already; without them the builds with npm and pip are skipped.
set -eu
root="$(cd "$(dirname "$0")/../../.." && pwd)"
t=$(mktemp -d)
trap 'rm -rf "$t"' EXIT
(cd "$root" && tools/slot env GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go test -c -o "$t/bldt.test" ./internal/builder)
tar -C "$root/packaging/systemd" -cf "$t/units.tar" nova-builder.socket nova-builder@.service nova-builder-narrow.socket nova-builder-narrow@.service nova-builder-border.service novabuild.slice
"$root/tools/vm" push "$t/bldt.test" /tmp/bldt.test
"$root/tools/vm" push "$t/units.tar" /tmp/bldt-units.tar
"$root/tools/vm" sh "rm -rf /tmp/bldt-units; mkdir /tmp/bldt-units; tar -C /tmp/bldt-units -xf /tmp/bldt-units.tar
sudo BLD_UNITS=/tmp/bldt-units BLD_NODE='${BLD_NODE:-}' BLD_PYTHON='${BLD_PYTHON:-}' /tmp/bldt.test -test.timeout 90s $*; r=\$?
rm -rf /tmp/bldt.test /tmp/bldt-units /tmp/bldt-units.tar; exit \$r"
