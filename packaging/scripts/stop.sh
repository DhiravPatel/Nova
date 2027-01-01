# Ends all parts, and the shells that outlive their worker on purpose.
stop_nova() {
  [ -d /run/systemd/system ] || return 0
  systemctl stop nova-updater.service nova-updater-watch.service nova-helper.socket nova-helper.service \
    nova-core.socket nova-core.service nova-web.service nova-private.service nova-preview.service nova-broker.socket nova-broker.service \
    nova-sender.socket nova-sender.service nova-data.socket nova-data.service nova-names.socket nova-names.service \
    nova-builder.socket nova-builder-narrow.socket 'nova-builder@*.service' 'nova-builder-narrow@*.service' nova-builder-border.service novabuild.slice 'nova-worker@*.socket' 'nova-worker@*.service' 2>/dev/null || true
  for g in /sys/fs/cgroup/system.slice/*/nova-worker@*.service/cgroup.kill; do
    if [ -e "$g" ]; then echo 1 > "$g" || true; fi
  done
}
disable_nova() {
  systemctl disable nova-core.socket nova-core.service nova-web.service nova-private.service nova-preview.service nova-helper.socket \
    nova-broker.socket nova-sender.socket nova-data.socket nova-names.socket nova-builder.socket nova-builder-narrow.socket nova-setup.service nova-updater-resume.service nova-updater-watch.service nova-entrance-return.service nova-firewall.service 2>/dev/null || true
}
# Deletes data and accounts, but only accounts that the install record names.
delete_nova() {
  for a in nova-web nova-core nova-engine nova-sender nova-data nova-names nova-ext; do
    if grep -q "\"name\": \"$a\"" /var/lib/nova/install.json 2>/dev/null && id "$a" >/dev/null 2>&1; then
      userdel "$a" 2>/dev/null || true
      groupdel "$a" 2>/dev/null || true
    fi
  done
  rm -rf /var/lib/nova /etc/nova /run/nova /run/nova-builder /run/systemd/system.control/novabuild.slice.d /usr/lib/nova
  # Holds only proofs that are being shown. /etc/nova-entrance stays, websites use it.
  rm -rf /var/lib/nova-entrance
}
