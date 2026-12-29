#!/bin/sh
set -e
#include stop.sh
case "$1" in
  purge)
    # `nova remove --data keep` keeps the records for some days.
    if [ "$NOVA_REMOVE" != keep ]; then delete_nova; fi ;;
esac
if [ -d /run/systemd/system ]; then systemctl daemon-reload || true; fi
