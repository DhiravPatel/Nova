#!/bin/sh
# An upgrade stops nothing here: the old parts work until the new ones start.
set -e
#include stop.sh
if [ "$1" = remove ]; then
  stop_nova
  disable_nova
fi
