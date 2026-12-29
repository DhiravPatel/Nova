#!/bin/sh
# Everything is done by the program itself: accounts, folders, keys, record.
set -e
case "$1" in
  configure)
    if [ -n "$2" ]; then /usr/bin/nova setup upgrade; else /usr/bin/nova setup; fi ;;
esac
