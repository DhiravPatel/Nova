package pkgapi

import (
	"regexp"
	"slices"
	"strings"
)

// Well-known packages that bring a service, with the ports of their starting
// settings. The lists of the sources do not tell this before the download.
var brings = map[string]Brings{}

// data are folders that a package fills with what people would miss. They are
// never removed here, whatever a package itself would do.
var data = []struct {
	rule *regexp.Regexp
	dirs []string
}{
	{regexp.MustCompile(`^(postgresql(-\d+)?|postgresql\d*-server|postgresql-server)$`), []string{"/var/lib/postgresql", "/var/lib/pgsql"}},
	{regexp.MustCompile(`^(default-)?mysql-(community-)?server(-core)?(-[\d.]+)?$|^mariadb-server(-core)?(-[\d.]+)?$|^percona-server-server.*$`), []string{"/var/lib/mysql"}},
	{regexp.MustCompile(`^(redis(-server)?|valkey(-server)?)$`), []string{"/var/lib/redis", "/var/lib/valkey"}},
	{regexp.MustCompile(`^mongodb(-org)?(-server)?$`), []string{"/var/lib/mongodb", "/var/lib/mongo"}},
	{regexp.MustCompile(`^(docker\.io|docker-ce|moby-engine)$`), []string{"/var/lib/docker"}},
	{regexp.MustCompile(`^(containerd|containerd\.io)$`), []string{"/var/lib/containerd"}},
	{regexp.MustCompile(`^podman$`), []string{"/var/lib/containers"}},
	{regexp.MustCompile(`^(elasticsearch|opensearch)$`), []string{"/var/lib/elasticsearch", "/var/lib/opensearch"}},
	{regexp.MustCompile(`^influxdb2?$`), []string{"/var/lib/influxdb"}},
	{regexp.MustCompile(`^rabbitmq-server$`), []string{"/var/lib/rabbitmq"}},
	{regexp.MustCompile(`^grafana(-enterprise)?$`), []string{"/var/lib/grafana"}},
	{regexp.MustCompile(`^(slapd|openldap-servers)$`), []string{"/var/lib/ldap"}},
	{regexp.MustCompile(`^(libvirt-daemon-system|libvirt-daemon)$`), []string{"/var/lib/libvirt/images"}},
	{regexp.MustCompile(`^(dovecot-core|dovecot|postfix|exim4-base)$`), []string{"/var/mail", "/var/vmail"}},
	{regexp.MustCompile(`^(nginx(-common)?|apache2|httpd)$`), []string{"/var/www"}},
}

func init() {
	for _, l := range []struct {
		service string
		ports   []int
		names   string
	}{
		{"nginx", []int{80}, "nginx nginx-core nginx-full nginx-light nginx-extras"}, {"apache2", []int{80}, "apache2"}, {"httpd", []int{80}, "httpd"},
		{"caddy", []int{80}, "caddy"}, {"haproxy", nil, "haproxy"}, {"varnish", []int{6081}, "varnish"}, {"squid", []int{3128}, "squid"},
		{"postgresql", []int{5432}, "postgresql postgresql-server"}, {"mysql", []int{3306}, "mysql-server default-mysql-server"}, {"mariadb", []int{3306}, "mariadb-server"},
		{"redis-server", []int{6379}, "redis redis-server"}, {"valkey-server", []int{6379}, "valkey valkey-server"}, {"mongod", []int{27017}, "mongodb mongodb-org mongodb-org-server"},
		{"memcached", []int{11211}, "memcached"}, {"rabbitmq-server", []int{5672}, "rabbitmq-server"}, {"mosquitto", []int{1883}, "mosquitto"},
		{"docker", nil, "docker.io docker-ce moby-engine"}, {"containerd", nil, "containerd containerd.io"}, {"php-fpm", nil, "php-fpm"},
		{"ssh", []int{22}, "openssh-server"}, {"vsftpd", []int{21}, "vsftpd"}, {"proftpd", []int{21}, "proftpd-core proftpd"}, {"smbd", []int{139, 445}, "samba"},
		{"nfs-server", []int{2049}, "nfs-kernel-server"}, {"rpcbind", []int{111}, "rpcbind"}, {"postfix", []int{25}, "postfix"}, {"exim4", []int{25}, "exim4 exim4-daemon-light"},
		{"dovecot", []int{110, 143}, "dovecot-core dovecot dovecot-imapd"}, {"named", []int{53}, "bind9 bind"}, {"dnsmasq", []int{53}, "dnsmasq"}, {"unbound", []int{53}, "unbound"},
		{"fail2ban", nil, "fail2ban"}, {"cups", []int{631}, "cups cups-daemon"}, {"avahi-daemon", []int{5353}, "avahi-daemon"}, {"cron", nil, "cron cronie"},
		{"prometheus", []int{9090}, "prometheus"}, {"prometheus-node-exporter", []int{9100}, "prometheus-node-exporter"}, {"grafana-server", []int{3000}, "grafana"},
		{"tomcat10", []int{8080}, "tomcat10"}, {"jenkins", []int{8080}, "jenkins"}, {"slapd", []int{389}, "slapd"}, {"snmpd", []int{161}, "snmpd net-snmp"},
		{"cockpit", []int{9090}, "cockpit cockpit-ws"}, {"transmission-daemon", []int{9091}, "transmission-daemon"}, {"syncthing", nil, "syncthing"}, {"coturn", []int{3478}, "coturn"},
		{"supervisor", nil, "supervisor"}, {"unattended-upgrades", nil, "unattended-upgrades"}, {"chrony", nil, "chrony"}, {"ufw", nil, "ufw"}, {"firewalld", nil, "firewalld"},
	} {
		for n := range strings.FieldsSeq(l.names) {
			brings[n] = Brings{Package: n, Service: l.service, Ports: append([]int{}, l.ports...)}
		}
	}
}

// BringsOf is the service that a package is known to bring.
func BringsOf(name string) (Brings, bool) { b, ok := brings[bare(name)]; return b, ok }

// bare is the name without its architecture.
func bare(name string) string { n, _, _ := strings.Cut(name, ":"); return n }

// DataOf are the folders with data of a package.
func DataOf(name string) []string {
	for _, d := range data {
		if d.rule.MatchString(bare(name)) {
			return d.dirs
		}
	}
	return nil
}

// Without these the server does not start, or nobody reaches it any more. The
// marks of the distribution come on top.
var vital = []*regexp.Regexp{
	regexp.MustCompile(`^(systemd|systemd-(sysv|resolved|timesyncd|boot|udev|libs|networkd|pam)|udev|init|init-system-helpers|dbus|dbus-(broker|daemon|common)|polkitd?|libpam-(runtime|modules|systemd).*|pam|login|passwd|shadow-utils|util-linux|mount|libc6|glibc|glibc-common|base-(files|passwd)|bash|dash|coreutils.*|sudo|filesystem|setup)$`),
	regexp.MustCompile(`^(apt|dpkg|rpm|dnf5?|yum|libdnf5?|librepo|libsolv|python3-dnf|python3-rpm)$`),
	regexp.MustCompile(`^(openssh-(server|sftp-server)|dropbear(-bin)?)$`),
	regexp.MustCompile(`^(netplan\.io|network-manager|NetworkManager|ifupdown2?|isc-dhcp-client|dhcpcd(-base)?|iproute2?|cloud-init|networkd-dispatcher)$`),
	regexp.MustCompile(`^(grub.*|shim(-signed|-x64|-aa64)?|initramfs-tools(-core|-bin)?|dracut(-config-.*)?|cryptsetup(-initramfs)?|lvm2|mdadm|e2fsprogs|xfsprogs|btrfs-progs|ca-certificates|selinux-policy(-targeted)?)$`),
	regexp.MustCompile(`^(redhat|rocky|almalinux|centos(-stream)?|fedora|oraclelinux|ubuntu|debian)-(release|repos|gpg-keys|keyring|archive-keyring)(-.*)?$`),
}

// Vital tells whether removing a package is refused. Kernels are decided by
// the caller, because all but the one that runs may go.
func Vital(name string) bool {
	n := bare(name)
	return n == Own || slices.ContainsFunc(vital, func(r *regexp.Regexp) bool { return r.MatchString(n) })
}

var kernel = regexp.MustCompile(`^(linux-(image|modules|headers|tools|cloud-tools|generic|virtual|aws|azure|gcp|gke|oracle|kvm|raspi|lowlatency)(-.*)?|kernel(-(core|modules|modules-core|modules-extra|devel|tools|tools-libs|rt.*|64k.*|uek.*))?)$`)

// Kernel tells whether a package belongs to the kernel, whose update only
// counts after a restart of the server.
func Kernel(name string) bool {
	return kernel.MatchString(bare(name))
}

// Image tells whether a package is a kernel itself, and of which version.
func Image(name string) (string, bool) {
	for _, p := range []string{"linux-image-unsigned-", "linux-image-", "linux-modules-extra-", "linux-modules-"} {
		if v, ok := strings.CutPrefix(bare(name), p); ok && v != "" && v[0] >= '0' && v[0] <= '9' {
			return v, true
		}
	}
	return "", false
}
