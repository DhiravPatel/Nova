#!/bin/bash
# An internet of its own for trials of domains, on a machine that can be thrown
# away. A network name space holds the addresses of the root servers, the open
# resolvers and a certificate authority (pebble); this machine gets a public
# address. The real authorities are closed, so that no trial ever reaches them.
#   outside.sh up FOLDER     FOLDER holds "outside" and "pebble"
#   outside.sh run COMMAND   as a visitor from the outside
#   outside.sh down
# Records are in /run/nova-outside/records ("name TYPE value"), the root of the
# authority's own address in root.pem, that of its certificates in issued.pem.
set -eu
[ "$(id -u)" = 0 ] || { echo "run as root"; exit 2; }
at=/run/nova-outside bin=/opt/nova-outside self=44.55.66.77 out=44.55.66.1 ca=44.55.66.5
world="198.41.0.4 170.247.170.2 192.33.4.12 199.7.91.13 192.203.230.10 192.5.5.241 192.112.36.4 198.97.190.53 192.36.148.17 192.58.128.30 193.0.14.129 199.7.83.42 202.12.27.33
 192.5.6.30 192.5.6.31 1.1.1.1 8.8.8.8 9.9.9.9 208.67.222.222 86.54.11.100 94.140.14.140 223.5.5.5 216.239.32.10"
real="acme-v02.api.letsencrypt.org acme-staging-v02.api.letsencrypt.org acme.zerossl.com api.zerossl.com"

down() {
  systemctl stop nova-outside-dns nova-outside-ca 2>/dev/null || true
  ip netns del outside 2>/dev/null || true
  ip link del outside0 2>/dev/null || true
  sed -i '/# nova-outside$/d' /etc/hosts
  rm -rf "$at" "$bin" /etc/netns/outside
  rmdir /etc/netns 2>/dev/null || true
}

case "${1:-}" in
up)
  from=$(cd "$2" && pwd)
  down
  mkdir -p "$at" "$bin"
  install -m 755 "$from/outside" "$from/pebble" "$bin/"
  for n in $real; do echo "127.0.0.1 $n # nova-outside" >> /etc/hosts; echo "::1 $n # nova-outside" >> /etc/hosts; done
  mkdir -p /etc/netns/outside; echo "nameserver 8.8.8.8" > /etc/netns/outside/resolv.conf
  ip netns add outside
  ip link add outside0 type veth peer name inside0 netns outside
  ip addr add $self/24 dev outside0; ip link set outside0 up
  o="ip -n outside"
  $o link set lo up; $o addr add $out/24 dev inside0; $o addr add $ca/24 dev inside0; $o link set inside0 up
  for a in $world; do $o addr add "$a/32" dev inside0; ip route add "$a/32" via $out src $self; done
  echo "ca.host.example A $ca" > "$at/records"
  # An authority of one's own is found, and checked, as the system finds names.
  resolvectl dns outside0 8.8.8.8; resolvectl domain outside0 '~example'; resolvectl default-route outside0 no
  cd "$at"
  openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 30 -subj "/CN=Trial root" -keyout root.key -out root.pem 2>/dev/null
  openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -subj "/CN=ca.host.example" -keyout ca.key -out ca.csr 2>/dev/null
  printf 'subjectAltName=DNS:ca.host.example\nextendedKeyUsage=serverAuth\n' > ext
  openssl x509 -req -in ca.csr -CA root.pem -CAkey root.key -CAcreateserial -days 30 -extfile ext -out ca.pem 2>/dev/null
  cat > pebble.json <<END
{"pebble": {"listenAddress": "$ca:443", "managementListenAddress": "$ca:15000", "certificate": "$at/ca.pem", "privateKey": "$at/ca.key",
 "httpPort": 80, "tlsPort": 443, "ocspResponderURL": "", "externalAccountBindingRequired": false, "retryAfter": {"authz": 1, "order": 1},
 "profiles": {"default": {"description": "90 days", "validityPeriod": 7776000}}}}
END
  systemd-run -q --unit nova-outside-dns -p NetworkNamespacePath=/run/netns/outside "$bin/outside" "$at/records"
  systemd-run -q --unit nova-outside-ca -p NetworkNamespacePath=/run/netns/outside -E PEBBLE_VA_NOSLEEP=1 "$bin/pebble" -config "$at/pebble.json" -dnsserver 8.8.8.8:53
  for _ in $(seq 40); do
    ip netns exec outside curl -sf --cacert root.pem --resolve ca.host.example:15000:$ca https://ca.host.example:15000/roots/0 -o issued.pem && exit 0
    sleep 0.25
  done
  echo "the authority does not answer"; journalctl -u nova-outside-ca -n 20 --no-pager; exit 1 ;;
run) shift; exec ip netns exec outside "$@" ;;
down) down ;;
*) sed -n 2,12p "$0"; exit 2 ;;
esac
