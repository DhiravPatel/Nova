#include stop.sh
if [ "$1" -eq 0 ]; then
  stop_nova
  disable_nova
fi
