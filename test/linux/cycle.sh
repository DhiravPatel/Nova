#!/bin/bash
# The whole life of an installation on a real machine with systemd: install,
# separation of the parts, update, three kinds of broken versions, a power cut
# in the middle, way back, removal. Needs root and changes the machine, so it
# runs only on machines that can be thrown away.
#   cycle.sh FOLDER      made by versions.sh; packages of this processor type
# In containers the check of the server refuses on purpose; set CONTAINER=1 to
# install the packages directly there.
# shellcheck disable=SC2015,SC2016 # ok and no never fail; conditions are evaluated later
set -u
work=$(cd "$1" && pwd)
here=$(cd "$(dirname "$0")" && pwd)
export NOVA_REPOSITORY=http://127.0.0.1:8099
bad=0
ok() { printf 'ok    %s\n' "$*"; }
no() { printf 'FAIL  %s\n' "$*"; bad=$((bad + 1)); }
is() { # name wanted got
  if [ "$2" = "$3" ]; then ok "$1"; else no "$1: wanted '$2', got '$3'"; fi
}
version() { curl -s --max-time 5 http://127.0.0.1:8443/api/v1/hello | sed -n 's/.*"version":"\([^"]*\)".*/\1/p'; }
phase() { sed -n 's/^ "phase": "\(.*\)",/\1/p' /var/lib/nova/updater/state.json 2>/dev/null; }
wait_phase() { # phases seconds
  for _ in $(seq $(($2 * 2))); do
    case " $1 " in *" $(phase) "*) return 0 ;; esac
    sleep 0.5
  done
  return 1
}
if command -v dpkg >/dev/null; then kind=deb; arch=$(dpkg --print-architecture); else kind=rpm; case $(uname -m) in x86_64) arch=amd64 ;; *) arch=arm64 ;; esac; fi
[ "$(id -u)" = 0 ] || { echo "run as root"; exit 2; }
[ ! -e /var/lib/nova ] && [ ! -e /etc/nova ] || { echo "NOVA is already here"; exit 2; }

listing() { find /etc /usr /var /opt /root /home -xdev -not -path "$work/*" -not -path '/var/log/*' -not -path '/var/cache/*' -not -path '/var/lib/apt/*' -not -path '/var/lib/dnf/*' -not -path '/var/tmp/*' -not -path '/var/lib/containerd/*' -not -path '/var/lib/docker/*' 2>/dev/null | sort; }
listing > "$work/before.txt"; cp /etc/passwd "$work/passwd"; cp /etc/group "$work/group"

echo "== a signed package source on this machine"
export GNUPGHOME="$work/gpg"
rm -rf "$work/gpg" "$work/repo" "$work/first"
mkdir -m 700 "$work/gpg"; mkdir "$work/first"
gpg --batch --quiet --passphrase '' --quick-gen-key 'NOVA throw-away test' rsa3072 sign 1d 2>/dev/null
key=$(gpg --list-keys --with-colons | awk -F: '/^fpr/{print $10;exit}')
cp "$work"/packages/nova-desktop_0.1.0_"$arch".$kind "$work"/packages/nova-desktop_0.2.0_"$arch".$kind "$work/first/"
"$here/repo.sh" "$work/first" "$work/repo" stable "$key" >/dev/null 2>&1 || no "the package source"
mkdir -p "$work/repo/$kind/pool"; cp "$work"/packages/*.$kind "$work/repo/$kind/pool/"
cp "$work/versions.json" "$work/repo/lists/"
systemd-run --quiet --unit=nvtest-http --working-directory="$work/repo" python3 -m http.server 8099 --bind 127.0.0.1
systemd-run --quiet --unit=nvtest-app sleep infinity
sleep 1

echo "== install"
install_pkg() { if [ $kind = deb ]; then dpkg -i "$1"; else rpm -U --nosignature "$1"; fi; }
if [ "${CONTAINER:-0}" = 1 ]; then
  install_pkg "$work/packages/nova-desktop_0.1.0_$arch.$kind" > "$work/install.log" 2>&1; is "the package installs" 0 $?
else
  start=$(date +%s)
  sh "$here/install.sh" --yes --version 0.1.0 > "$work/install.log" 2>&1; is "INS-03-T01 one-line installation" 0 $?
  echo "      it took $(($(date +%s) - start)) seconds (INS-02: under 120)"
fi
# Nothing after this could tell anything about NOVA.
[ "$bad" = 0 ] || { tail -30 "$work/install.log"; systemctl stop nvtest-http nvtest-app; exit 1; }
is "version 0.1.0 answers" 0.1.0 "$(version)"
grep -q 'ssh -N -L 8443' "$work/install.log" && ok "the tunnel command is shown" || no "the tunnel command is shown"
grep -Eq '^ +[A-Z0-9]{4}(-[A-Z0-9]{4})+[[:space:]]*$' "$work/install.log" && ok "a code is shown" || no "a code is shown"
nova check >/dev/null || [ "${CONTAINER:-0}" = 1 ] || no "nova check"
nova setup > /dev/null 2>&1; is "INS-R5 setup may be repeated" 0 $?
outside=$(ss -Hltnp | grep '"nova"' | awk '{print $4}' | grep -Ev '^(127\.0\.0\.1|\[::1\]):844[34]$')
is "INS-R1 nothing listens outside of the inner address" "" "$outside"

echo "== separation of the parts"
python3 - <<'PY'
import os, pwd, socket, sys
may = {"core": "nova-web", "helper": "nova-core", "broker": "nova-core", "sender": "nova-core", "data": "nova-core", "names": "nova-core", "builder": "nova-core", "builder-narrow": "nova-core"}
bad = 0
for a in ["nova-web", "nova-core", "nova-engine", "nova-sender", "nova-data", "nova-names", "nova-ext", "nobody"]:
    for s, who in may.items():
        pid = os.fork()
        if pid == 0:
            p = pwd.getpwnam(a); os.initgroups(a, p.pw_gid); os.setgid(p.pw_gid); os.setuid(p.pw_uid)
            try: socket.socket(socket.AF_UNIX).connect("/run/nova/%s.sock" % s); os._exit(0)
            except PermissionError: os._exit(1)
        got = os.waitstatus_to_exitcode(os.waitpid(pid, 0)[1]) == 0
        if got != (a == who): bad += 1; print("FAIL ", a, "reaches" if got else "cannot reach", s)
print("ok    each socket opens for exactly one account" if not bad else "")
sys.exit(bad)
PY
bad=$((bad + $?))
mkdir -p /run/systemd/system/nova-core.service.d
cat > /usr/local/bin/nvtest-net <<'PY'
import socket
try: socket.socket(socket.AF_INET); print("NVTEST network")
except OSError: print("NVTEST none")
PY
printf '[Service]\nExecStartPre=/usr/bin/python3 /usr/local/bin/nvtest-net\n' > /run/systemd/system/nova-core.service.d/t.conf
systemctl daemon-reload; systemctl restart nova-core; sleep 1
is "core has no network" "NVTEST none" "$(journalctl -u nova-core -o cat --no-pager | grep NVTEST | tail -1)"
rm -rf /run/systemd/system/nova-core.service.d /usr/local/bin/nvtest-net; systemctl daemon-reload; systemctl restart nova-core

echo "== a shell of a person"
person=${SUDO_USER:-nvtest}
id "$person" >/dev/null 2>&1 || useradd -m "$person"
systemctl start "nova-worker@$person.socket"
python3 -c 'import socket,sys; socket.socket(socket.AF_UNIX).connect("/run/nova/worker-%s.sock" % sys.argv[1])' "$person"; sleep 1
is "the worker runs as the person" "$person" "$(ps -o user:32= -p "$(systemctl show -p MainPID --value "nova-worker@$person")" | tr -d ' ')"
setsid sleep 77777 >/dev/null 2>&1 </dev/null & shell=$!
echo $shell > "/sys/fs/cgroup$(systemctl show -p ControlGroup --value "nova-worker@$person")/cgroup.procs"
systemctl restart "nova-worker@$person"; [ -x /usr/bin/nova-keeper ] || no "the keeper is installed"; kill -0 $shell 2>/dev/null; is "a shell survives the restart of its worker" 0 $?

update() { nova update --yes --watch 2 "$@" > "$work/update.log" 2>&1; }
echo "== an update"
# As if the version before did not have this part yet.
systemctl stop nova-builder.socket
update; is "UPD-02-T01 update" 0 $?
is "a part that is new answers at once" active "$(systemctl is-active nova-builder.socket)"
is "version 0.2.0 answers" 0.2.0 "$(version)"
sed -n 's/^\(Version.*\)/      \1/p' "$work/update.log"
kill -0 $shell 2>/dev/null; is "UPD-R3 the shell survived the update" 0 $?
echo "      waiting two minutes until it is kept"
wait_phase kept 180; is "it is kept" kept "$(phase)"

echo "== broken versions"
cp "$work/versions-all.json" "$work/repo/lists/versions.json"
broken() { # version what expected-phase limit
  update --version "$1"; t=$(date +%s)
  wait_phase "$3" "$4"; is "$2: $3" "$3" "$(phase)"
  [ "$3" != returned ] || echo "      returned $(($(date +%s) - t)) seconds after the console was free again"
  is "$2: 0.2.0 answers" 0.2.0 "$(version)"
  is "$2: the package manager says the same" 0.2.0 "$(installed)"
}
installed() { if [ $kind = deb ]; then dpkg-query -W -f '${Version}' nova-desktop | sed 's/-1$//'; else rpm -q --qf '%{VERSION}' nova-desktop; fi; }
broken 0.5.0 "UPD-02-T02 cannot read the records" failed 60
grep -q 'could not read your settings, so nothing was changed' "$work/update.log" && ok "UPD-02-E1 is shown" || no "UPD-02-E1 is shown"
broken 0.3.0 "UPD-02-T03 never starts" returned 120
broken 0.4.0 "ends after some seconds" returned 150
kill -0 $shell 2>/dev/null; is "the shell survived all of this" 0 $?
nova setup >/dev/null 2>&1

echo "== a changed package and an old list"
echo x >> "$work/repo/$kind/pool/nova-desktop_0.4.0_$arch.$kind"; rm -f /var/lib/nova/updater/packages/0.4.0.*
update --version 0.4.0; is "a changed package is refused" failed "$(phase)"
cp "$work/versions.json" "$work/repo/lists/versions.json"
nova update --check > "$work/update.log" 2>&1; grep -q 'older than one seen before' "$work/update.log" && ok "UPD-01-T04 an older list is refused" || no "UPD-01-T04 an older list is refused"

echo "== power cuts in the middle of the exchange"
cut_at() { # moment command
  nova update --yes --watch 2 --version 0.4.0 --list "$work/versions-all.json" >/dev/null 2>&1 &
  waiter=$!
  for _ in $(seq 2000); do eval "$2" && break; sleep 0.02; done
  # As a power cut: everything ends at once and nothing can tidy up. Then the
  # units run in the order of a start of the machine.
  systemctl kill -s KILL --kill-whom=all nova-updater nova-core nova-web nova-preview 2>/dev/null
  pkill -KILL -x dpkg; pkill -KILL -x rpm
  seen=$(phase)
  systemctl mask --runtime --now nova-core.service nova-web.service nova-preview.service >/dev/null 2>&1
  systemctl unmask --runtime nova-core.service nova-web.service nova-preview.service >/dev/null 2>&1
  kill $waiter 2>/dev/null; wait $waiter 2>/dev/null
  systemctl start nova-updater-resume; r=$?
  systemctl start nova-core nova-web nova-preview; systemctl start nova-updater-watch
  is "$1 (phase $seen): the repair ends well" 0 $r
  wait_phase "returned failed" 60; is "$1: 0.2.0 answers" 0.2.0 "$(version)"; is "$1: 0.2.0 is installed" 0.2.0 "$(installed)"
  [ ! -e /var/lib/nova/updater/program ] && ok "$1: nothing is left to repair" || no "$1: nothing is left to repair"
  systemctl stop nova-updater-resume
}
cp "$work/packages/nova-desktop_0.4.0_$arch.$kind" "$work/repo/$kind/pool/"
cut_at "while the package is exchanged" '[ "$(phase)" = switching ]'
cut_at "after the new program is there" '[ "$(phase)" = switching ] && [ "$(/usr/bin/nova version 2>/dev/null)" = 0.4.0 ]'
cut_at "while it returns" '[ "$(phase)" = returning ]'

echo "== back to the version before"
nova update --back --yes --watch 2 > "$work/update.log" 2>&1; is "UPD-02-T09 go back" 0 $?
is "version 0.1.0 answers" 0.1.0 "$(version)"

echo "== an upgrade by the package manager"
wait_phase kept 180
install_pkg "$work/packages/nova-desktop_0.2.0_$arch.$kind" > "$work/upgrade.log" 2>&1; is "the upgrade" 0 $?
is "version 0.2.0 answers" 0.2.0 "$(version)"
kill -0 $shell 2>/dev/null; is "the shell survived the upgrade" 0 $?
[ -s /var/lib/nova/updater/before-0.1.0/records.db ] && ok "the records from before are stored" || no "the records from before are stored"

echo "== remove and keep the data"
echo wrong | nova remove > "$work/remove.log" 2>&1; is "a wrong name changes nothing" 0.2.0 "$(version)"
sum=$(sha256sum /var/lib/nova/keys/master.key)
nova remove --yes > "$work/remove.log" 2>&1; is "INS-16-T01 removal" 0 $? ; [ "$bad" = 0 ] || tail -5 "$work/remove.log"
is "the application runs on" active "$(systemctl is-active nvtest-app)"
sleep 1; kill -0 $shell 2>/dev/null; is "the shell inside NOVA has ended" 1 $?
[ ! -e /usr/bin/nova ] && ok "the program is gone" || no "the program is gone"
is "the kept data belong to root" "" "$(find /var/lib/nova ! -user root)"
is "a timer deletes them later" active "$(systemctl is-active nova-kept-data.timer)"
echo "== install again: the records are back"
install_pkg "$work/packages/nova-desktop_0.2.0_$arch.$kind" > "$work/install2.log" 2>&1; is "the second installation" 0 $?
is "INS-16-T10 the same key" "$sum" "$(sha256sum /var/lib/nova/keys/master.key)"
is "it answers" 0.2.0 "$(version)"
[ ! -e /etc/systemd/system/nova-kept-data.timer ] && ok "the timer is gone" || no "the timer is gone"

echo "== remove, export and delete"
start=$(date +%s)
nova remove --yes --data export --to "$work/export.tar.gz" > "$work/remove.log" 2>&1; is "removal with export" 0 $?
echo "      it took $(($(date +%s) - start)) seconds (INS-16: under 120)"
is "the export has settings and the audit log" 3 "$(tar tzf "$work/export.tar.gz" | wc -l)"
systemctl stop nvtest-http nvtest-app
[ "$person" != nvtest ] || userdel -r nvtest 2>/dev/null
listing > "$work/after.txt"
left=$(comm -13 "$work/before.txt" "$work/after.txt" | grep -i nova)
is "nothing of NOVA is left" "" "$left"
is "the accounts are as before" "" "$(diff "$work/passwd" /etc/passwd; diff "$work/group" /etc/group)"
is "no unit is left" "" "$(systemctl list-unit-files --no-legend 'nova*'; systemctl list-units --all --no-legend 'nova*')"
[ ! -e /run/nova ] && ok "no socket is left" || no "no socket is left"

echo; if [ "$bad" = 0 ]; then echo "ALL GOOD"; else echo "$bad FAILED"; exit 1; fi
