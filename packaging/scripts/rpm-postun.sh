#include stop.sh
if [ "$1" -eq 0 ] && { [ "$NOVA_REMOVE" = delete ] || [ "$NOVA_REMOVE" = export ]; }; then delete_nova; fi
if [ -d /run/systemd/system ]; then systemctl daemon-reload || true; fi
