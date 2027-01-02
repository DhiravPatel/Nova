#!/bin/bash
# The safety timer on a whole system of its own: changes of the firewall and of
# SSH are made, every program of NOVA is killed, and the old state has to come
# back, by the timer and after the machine was cut off and started again. The
# machine is a container with systemd and a network of its own, so the server
# on which this runs keeps its firewall and its SSH.
#   safety.sh FOLDER     with nova, sec.test and nova-firewall.service
# Made by:
#   GOOS=linux go build -o FOLDER/nova ./cmd/nova
#   GOOS=linux go test -c -o FOLDER/sec.test ./internal/helper/sec
#   cp packaging/systemd/nova-firewall.service FOLDER
# shellcheck disable=SC2015 # ok and no never fail
set -u
work=$(cd "$1" && pwd) name=nv-sec-safety bad=0
trap 'docker rm -f "$name" >/dev/null 2>&1' EXIT
ok() { printf 'ok    %s\n' "$*"; }
no() { printf 'FAIL  %s\n' "$*"; bad=$((bad + 1)); }
is() { if [ "$2" = "$3" ]; then ok "$1"; else no "$1: wanted '$2', got '$3'"; fi; }
in_() { docker exec "$name" sh -c "$1"; }

docker build -q -t nv-sec-safety - >/dev/null <<'D' || exit 2
FROM ubuntu:24.04
RUN apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends systemd systemd-sysv dbus libpam-systemd nftables ufw iproute2 openssh-server openssh-client sudo procps sshpass
RUN mkdir -p /var/log/journal /var/lib/nova && useradd -m -s /bin/bash -G sudo nvadmin && echo nvadmin:pw-admin | chpasswd \
 && ssh-keygen -q -t ed25519 -N '' -f /root/key && install -d -m 700 -o nvadmin -g nvadmin /home/nvadmin/.ssh && install -m 600 -o nvadmin -g nvadmin /root/key.pub /home/nvadmin/.ssh/authorized_keys \
 && printf 'PasswordAuthentication yes\n' > /etc/ssh/sshd_config.d/50-cloud-init.conf \
 && printf '[Socket]\nListenStream=5432\nAccept=yes\n[Install]\nWantedBy=sockets.target\n' > /etc/systemd/system/trial.socket \
 && printf '[Service]\nExecStart=/bin/echo hello\nStandardOutput=socket\n' > /etc/systemd/system/trial@.service \
 && systemctl enable trial.socket ssh.service && systemctl disable ssh.socket ufw.service
STOPSIGNAL SIGRTMIN+3
CMD ["/sbin/init"]
D
docker rm -f "$name" >/dev/null 2>&1
docker create --name "$name" --network none --privileged --cgroupns=private --tmpfs /run --tmpfs /tmp:exec nv-sec-safety >/dev/null || exit 2
for f in nova:/usr/bin/nova sec.test:/usr/local/bin/sec.test nova-firewall.service:/usr/lib/systemd/system/nova-firewall.service; do docker cp -q "$work/${f%%:*}" "$name:${f#*:}" || exit 2; done

# A stranger in the internet, after every start anew.
up() {
  docker start "$name" >/dev/null
  for _ in $(seq 60); do case "$(in_ 'systemctl is-system-running' 2>/dev/null)" in running | degraded) break ;; esac; sleep 1; done
  in_ 'ip netns add out; ip link add eth9 type veth peer name o netns out; ip addr add 203.0.113.10/24 dev eth9; ip link set eth9 up; ip route add default dev eth9
ip -n out addr add 203.0.113.50/24 dev o; ip -n out link set o up; ip -n out link set lo up' || no "the network of the test"
}
cut() { docker kill -s KILL "$name" >/dev/null; } # no program has time to do anything
door() { if in_ "ip netns exec out timeout 2 bash -c 'exec 3<>/dev/tcp/203.0.113.10/5432; read -r x <&3; [ \"\$x\" = hello ]' 2>/dev/null"; then echo open; else echo closed; fi; }
words() { if in_ 'sshpass -p pw-admin ssh -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o PubkeyAuthentication=no nvadmin@127.0.0.1 true 2>/dev/null'; then echo taken; else echo refused; fi; }
key() { in_ 'ssh -i /root/key -o BatchMode=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null nvadmin@127.0.0.1 true 2>/dev/null'; }
# The change is made by the code of the helper, which then kills itself.
change() { docker exec -e NV_SEC_STEP="$1" "$name" /usr/local/bin/sec.test -test.run '^TestStepOfSafety$' -test.v > "$work/step.log" 2>&1; grep -q 'step: waits' "$work/step.log" && ok "the change “$1” is made and waits" || { no "the change $1"; cat "$work/step.log"; }; }
alive() { in_ 'pgrep -c "^(nova|sec.test)$"' ; }
last() { in_ "cd /var/lib/nova/helper/safety && cat \$(ls -t ./*.json | head -1)" | sed -n 's/.*"state":"\([a-z]*\)".*"reason":"\([a-z]*\)".*/\1 \2/p'; }
back() { for _ in $(seq 90); do [ "$($1)" = "$2" ] && break; sleep 1; done; "$1"; }
armed() { in_ 'ls /etc/systemd/system/nova-safety-boot.service /etc/systemd/system/sysinit.target.wants/nova-safety-boot.service 2>/dev/null | wc -l'; }
files() { in_ 'cd /etc && sha256sum ssh/sshd_config ssh/sshd_config.d/* ufw/user.rules ufw/user6.rules ufw/ufw.conf'; }

up
in_ 'systemctl daemon-reload; systemctl enable nova-firewall.service 2>/dev/null'
in_ 'sudo -u nvadmin true'; key || no "a sign-in with a key"
is "the door is open before" open "$(door)"
before=$(files)

echo "== firewall: nobody confirms, and no program of NOVA is left"
change firewall-1
is "the door is closed" closed "$(door)"
is "no program of NOVA runs" 0 "$(alive)"
is "the timer opens it again" open "$(back door open)"
is "the record says why" "returned timer" "$(last)"
is "nothing is left for the start" 0 "$(armed)"

echo "== firewall: the machine is cut off while the change waits"
change firewall-10
is "the door is closed" closed "$(door)"
is "the start is prepared" 2 "$(armed)"
cut; up
is "after the start the door is open" open "$(door)"
is "the record says why" "returned start" "$(last)"
is "nothing is left for the start" 0 "$(armed)"
is "no rule of NOVA is left" "" "$(in_ 'nft list table inet nova_firewall 2>/dev/null | grep dport')"

echo "== firewall: confirmed from a new connection, it stays after a cut"
change firewall-10
in_ 'nova confirm' >/dev/null 2>&1 && no "confirmed without a new connection" || ok "without a new connection nothing is confirmed"
in_ 'ssh -f -i /root/key -o BatchMode=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null nvadmin@127.0.0.1 sleep 20 2>/dev/null </dev/null >/dev/null'
in_ 'nova confirm' && ok "confirmed" || no "nova confirm"
cut; up
is "after the start the door is still closed" closed "$(door)"
change firewall-forget-10; in_ 'ssh -f -i /root/key -o BatchMode=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null nvadmin@127.0.0.1 sleep 20 2>/dev/null </dev/null >/dev/null'; in_ 'nova confirm' >/dev/null || no "confirming the way back"
is "the door is open again" open "$(door)"

echo "== SSH: nobody confirms"
is "passwords are taken before" taken "$(words)"
change ssh-1
is "passwords are refused" refused "$(words)"
key && ok "the key still opens" || no "the key still opens"
is "the timer takes it back" taken "$(back words taken)"
is "every file is as before" "$before" "$(files)"
echo "== SSH: the machine is cut off while the change waits"
change ssh-10
is "passwords are refused" refused "$(words)"
cut; up
is "after the start passwords are taken" taken "$(back words taken)"
is "the record says why" "returned start" "$(last)"
is "every file is as before" "$before" "$(files)"

echo "== with ufw"
in_ 'ufw allow 22/tcp >/dev/null && ufw --force enable >/dev/null' || no "ufw"
before=$(files)
is "ufw keeps the door closed" closed "$(door)"
change open-1
is "the door is open" open "$(door)"
is "the timer closes it again" closed "$(back door closed)"
is "every file is as before" "$before" "$(files)"
change open-10
is "the door is open" open "$(door)"
cut; up
is "after the start the door is closed" closed "$(back door closed)"
is "every file is as before" "$before" "$(files)"
key && ok "SSH is open" || no "SSH is open"
[ "$bad" = 0 ] && echo "all fine" || echo "$bad failures"
exit "$bad"
