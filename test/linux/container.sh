#!/bin/bash
# Runs cycle.sh in a container that starts systemd, for one system.
#   container.sh debian:13 FOLDER
# The container is privileged, because systemd limits its services by the
# means of the kernel. Run it only on machines that can be thrown away.
set -eu
system=$1 work=$(cd "$2" && pwd)
engine=$(command -v podman || command -v docker)
name=nvtest-$(echo "$system" | tr -c 'a-z0-9\n' -)
from=docker.io/library/$system
here=$(cd "$(dirname "$0")" && pwd)
trap '"$engine" rm -f "$name" >/dev/null 2>&1 || true' EXIT
"$engine" build -q -t "$name" --build-arg "FROM=$from" -f "$here/system.Dockerfile" "$here" >/dev/null
"$engine" run -d --name "$name" --privileged --cgroupns=private --tmpfs /run --tmpfs /tmp:exec -v "$work:/work:ro" "$name" >/dev/null
for _ in $(seq 60); do
  s=$("$engine" exec "$name" systemctl is-system-running 2>/dev/null || true)
  case "$s" in running | degraded) break ;; esac
  sleep 1
done
"$engine" exec -e CONTAINER=1 "$name" sh -c 'cp -R /work /tmp/t && bash /tmp/t/cycle.sh /tmp/t </dev/null'
