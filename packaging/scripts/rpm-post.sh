set -e
if [ "$1" -gt 1 ]; then /usr/bin/nova setup upgrade; else /usr/bin/nova setup; fi
