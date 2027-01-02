package wire

import (
	"net/netip"
	"strings"
)

func ips(l ...string) (out []netip.Addr) {
	for _, s := range l {
		out = append(out, netip.MustParseAddr(s))
	}
	return out
}

func nets(s string) (out []netip.Prefix) {
	for _, x := range strings.Fields(s) {
		out = append(out, netip.MustParsePrefix(x))
	}
	return out
}

// rootServers: https://www.iana.org/domains/root/servers, compared 2026-12-30.
var rootServers = []host{
	{"a.root-servers.net", ips("198.41.0.4", "2001:503:ba3e::2:30")},
	{"b.root-servers.net", ips("170.247.170.2", "2801:1b8:10::b")},
	{"c.root-servers.net", ips("192.33.4.12", "2001:500:2::c")},
	{"d.root-servers.net", ips("199.7.91.13", "2001:500:2d::d")},
	{"e.root-servers.net", ips("192.203.230.10", "2001:500:a8::e")},
	{"f.root-servers.net", ips("192.5.5.241", "2001:500:2f::f")},
	{"g.root-servers.net", ips("192.112.36.4", "2001:500:12::d0d")},
	{"h.root-servers.net", ips("198.97.190.53", "2001:500:1::53")},
	{"i.root-servers.net", ips("192.36.148.17", "2001:7fe::53")},
	{"j.root-servers.net", ips("192.58.128.30", "2001:503:c27::2:30")},
	{"k.root-servers.net", ips("193.0.14.129", "2001:7fd::1")},
	{"l.root-servers.net", ips("199.7.83.42", "2001:500:9f::42")},
	{"m.root-servers.net", ips("202.12.27.33", "2001:dc3::35")},
}

// open is a name server that answers everybody. The second address is used
// where the first cannot be reached.
type open struct {
	where string
	addrs []netip.Addr
}

// openServers belong to operators in different parts of the world. Those that
// filter also have addresses without a filter, which are used here.
var openServers = []open{
	{"Cloudflare", ips("1.1.1.1", "2606:4700:4700::1111")},
	{"Google", ips("8.8.8.8", "2001:4860:4860::8888")},
	{"Quad9", ips("9.9.9.9", "2620:fe::fe")},
	{"OpenDNS", ips("208.67.222.222", "2620:119:35::35")},
	{"DNS4EU", ips("86.54.11.100", "2a13:1001::86:54:11:100")},
	{"AdGuard", ips("94.140.14.140", "2a10:50c0::1:ff")},
	{"AliDNS", ips("223.5.5.5", "2400:3200::1")},
}

// providers are known from the names of their servers: a piece of the name
// that no other provider has.
var providers = []struct{ part, name string }{
	{".ns.cloudflare.com", "Cloudflare"}, {".awsdns-", "Amazon Route 53"}, {".googledomains.com", "Google Cloud DNS"}, {".azure-dns.", "Azure DNS"},
	{".domaincontrol.com", "GoDaddy"}, {".registrar-servers.com", "Namecheap"}, {".namecheaphosting.com", "Namecheap"}, {".ui-dns.", "IONOS"}, {".1and1.", "IONOS"},
	{".digitalocean.com", "DigitalOcean"}, {".hetzner.com", "Hetzner"}, {".hetzner.de", "Hetzner"}, {".first-ns.de", "Hetzner"}, {".second-ns.de", "Hetzner"}, {".second-ns.com", "Hetzner"},
	{".ovh.net", "OVHcloud"}, {".ovh.ca", "OVHcloud"}, {".anycast.me", "OVHcloud"}, {".gandi.net", "Gandi"}, {".porkbun.com", "Porkbun"}, {".linode.com", "Akamai (Linode)"}, {".vultr.com", "Vultr"},
	{".dnsimple.com", "DNSimple"}, {".dnsimple-edge.", "DNSimple"}, {".dnsmadeeasy.com", "DNS Made Easy"}, {".nsone.net", "NS1"}, {".akam.net", "Akamai"}, {".ultradns.", "UltraDNS"},
	{".vercel-dns.com", "Vercel"}, {".wixdns.net", "Wix"}, {".squarespacedns.com", "Squarespace"}, {".name-services.com", "Enom"}, {".name.com", "Name.com"},
	{".dynadot.com", "Dynadot"}, {".dreamhost.com", "DreamHost"}, {".bluehost.com", "Bluehost"}, {".hostgator.com", "HostGator"}, {".siteground.net", "SiteGround"}, {".dns-parking.com", "Hostinger"},
	{".strato.de", "Strato"}, {".rzone.de", "Strato"}, {".inwx.", "INWX"}, {".netcup.net", "netcup"}, {".kasserver.com", "ALL-INKL"}, {".scaleway.com", "Scaleway"}, {".online.net", "Scaleway"},
	{".infomaniak.ch", "Infomaniak"}, {".transip.", "TransIP"}, {".desec.io", "deSEC"}, {".desec.org", "deSEC"}, {".he.net", "Hurricane Electric"}, {".afraid.org", "FreeDNS"}, {".duckdns.org", "Duck DNS"},
	{".cloudns.", "ClouDNS"}, {".bunny.net", "bunny.net"}, {".hichina.com", "Alibaba Cloud"}, {".alidns.com", "Alibaba Cloud"}, {".dnspod.net", "DNSPod"}, {".yandex.net", "Yandex"}, {".reg.ru", "REG.RU"},
	{".spaceship.net", "Spaceship"}, {".contabo.net", "Contabo"}, {".simply.com", "Simply.com"}, {".loopia.se", "Loopia"}, {".one.com", "one.com"}, {".oraclecloud.net", "Oracle Cloud"}, {".hover.com", "Hover"},
}

func providerOf(servers []string) string {
	for _, s := range servers {
		for _, p := range providers {
			if i := strings.Index("."+s, p.part); i >= 0 && (p.part[len(p.part)-1] == '.' || p.part[len(p.part)-1] == '-' || strings.HasSuffix(s, p.part[1:])) {
				return p.name
			}
		}
	}
	return ""
}

// shields are services that stand in front of a server and receive its
// visitors. The lists were taken from the operators on 2026-12-30:
//
//	Cloudflare  https://www.cloudflare.com/ips-v4 and /ips-v6
//	Fastly      https://api.fastly.com/public-ip-list
//	CloudFront  https://ip-ranges.amazonaws.com/ip-ranges.json, only the large ranges, which visitors see
//	Imperva     https://my.imperva.com/api/integration/v1/ips
//	Sucuri      the ranges its documentation asks to permit
//
// An old list only means that a new range is not recognised: the page then
// says that the name leads elsewhere, and the certificate still works, because
// the proof is really opened before that.
var shields = []struct {
	name string
	nets []netip.Prefix
}{
	{"Cloudflare", nets(`173.245.48.0/20 103.21.244.0/22 103.22.200.0/22 103.31.4.0/22 141.101.64.0/18 108.162.192.0/18 190.93.240.0/20 188.114.96.0/20
		197.234.240.0/22 198.41.128.0/17 162.158.0.0/15 104.16.0.0/13 104.24.0.0/14 172.64.0.0/13 131.0.72.0/22
		2400:cb00::/32 2606:4700::/32 2803:f800::/32 2405:b500::/32 2405:8100::/32 2a06:98c0::/29 2c0f:f248::/32`)},
	{"Fastly", nets(`23.235.32.0/20 43.249.72.0/22 90.98.0.0/17 90.98.128.0/18 103.244.50.0/24 103.245.222.0/23 103.245.224.0/24 104.156.80.0/20 140.248.64.0/18
		140.248.128.0/17 146.75.0.0/17 151.101.0.0/16 157.52.64.0/18 167.82.0.0/17 167.82.128.0/20 167.82.160.0/20 167.82.224.0/20 172.111.64.0/18
		185.31.16.0/22 199.27.72.0/21 199.232.0.0/16 2a04:4e40::/32 2a04:4e42::/31 2a04:4e44::/32`)},
	{"Amazon CloudFront", nets(`3.160.0.0/13 3.168.0.0/14 3.172.0.0/17 3.173.0.0/16 3.174.0.0/15 13.32.0.0/15 13.35.0.0/16 13.224.0.0/14 13.249.0.0/16 15.158.0.0/16
		18.64.0.0/14 18.68.0.0/16 18.154.0.0/15 18.160.0.0/15 18.164.0.0/15 18.172.0.0/15 18.238.0.0/15 18.244.0.0/15 52.46.0.0/18 52.84.0.0/15 52.124.128.0/17
		52.222.128.0/17 54.182.0.0/16 54.192.0.0/16 54.230.0.0/17 54.230.128.0/18 54.239.128.0/18 54.240.128.0/18 64.252.64.0/18 64.252.128.0/18 65.8.0.0/16
		65.9.0.0/17 65.9.128.0/18 70.132.0.0/18 71.152.0.0/17 99.84.0.0/16 99.86.0.0/16 108.138.0.0/15 108.156.0.0/14 130.176.0.0/17 143.204.0.0/16
		144.220.0.0/16 2600:9000:1000::/36 2600:9000:2000::/35 2600:9000:4000::/36 2600:9000:6000::/36 2600:9000:f000::/38 2600:9000:f600::/39 2600:9000:f800::/37`)},
	{"Imperva", nets(`199.83.128.0/21 198.143.32.0/19 149.126.72.0/21 103.28.248.0/22 185.11.124.0/22 192.230.64.0/18 45.64.64.0/22 107.154.0.0/16 45.60.0.0/16
		45.223.0.0/16 131.125.128.0/17 2a02:e980::/29`)},
	{"Sucuri", nets("192.88.134.0/23 185.93.228.0/22 66.248.200.0/22 208.109.0.0/22 2a02:fe80::/29")},
}

// Shield names the protective service to which an address belongs, for other
// modules, or "". It asks nobody.
func Shield(a netip.Addr) string { return shieldOf(clean(a)) }

func shieldOf(a netip.Addr) string {
	for _, s := range shields {
		if inside(s.nets, a) {
			return s.name
		}
	}
	return ""
}
