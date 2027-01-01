package pkg

import (
	"slices"
	"strings"
)

// wanted are packages that people look for with everyday words, which their
// own descriptions often do not contain. The first names fit Debian, later
// ones Red Hat; what does not exist on a system is not shown.
var wanted = []struct{ words, names string }{
	{"picture image photo converter convert resize", "imagemagick ImageMagick graphicsmagick libvips-tools vips-tools webp libwebp-tools"},
	{"video converter convert cut audio sound record", "ffmpeg ffmpeg-free sox mkvtoolnix"},
	{"pdf converter convert text", "poppler-utils qpdf ghostscript pandoc wkhtmltopdf"},
	{"text recognition ocr scan", "tesseract-ocr tesseract"},
	{"web server website http", "nginx apache2 httpd caddy"},
	{"database sql server", "postgresql postgresql-server mariadb-server mysql-server sqlite3 sqlite"},
	{"cache memory store queue", "redis-server redis valkey memcached"},
	{"message queue broker", "rabbitmq-server mosquitto"},
	{"monitor processes cpu memory load", "htop btop glances atop sysstat iotop"},
	{"disk usage space size folder", "ncdu duf"},
	{"network traffic bandwidth monitor", "iftop nethogs vnstat iperf3"},
	{"network scan ports scanner", "nmap"},
	{"network trace route ping test", "mtr-tiny mtr traceroute iputils-ping iputils tcpdump"},
	{"dns lookup name query", "dnsutils bind-utils whois"},
	{"download file fetch http", "curl wget aria2"},
	{"copy files sync synchronise backup", "rsync rclone restic borgbackup"},
	{"zip archive unpack compress extract", "zip unzip p7zip-full p7zip zstd xz-utils xz tar"},
	{"text editor edit", "nano vim neovim micro emacs-nox"},
	{"json xml read filter", "jq yq xmlstarlet"},
	{"search text files find fast", "ripgrep fd-find silversearcher-ag"},
	{"terminal windows sessions split", "tmux screen zellij"},
	{"shell command line comfortable", "zsh fish bash-completion"},
	{"version control source code", "git git-lfs subversion mercurial"},
	{"compiler build c tools", "build-essential gcc make cmake"},
	{"block attack login brute force", "fail2ban"},
	{"firewall", "ufw firewalld nftables"},
	{"vpn tunnel private network", "wireguard-tools openvpn"},
	{"virus malware scanner", "clamav rkhunter chkrootkit"},
	{"security check audit hardening", "lynis auditd audit"},
	{"certificate tls https", "certbot openssl"},
	{"mail server send email", "postfix msmtp dovecot-core dovecot mailutils mailx"},
	{"proxy balancer load", "haproxy squid varnish"},
	{"file share windows network drive", "samba nfs-kernel-server nfs-utils"},
	{"ftp upload", "vsftpd lftp"},
	{"time clock sync", "chrony"},
	{"printer print", "cups"},
	{"fonts letters", "fonts-dejavu fonts-liberation fonts-noto dejavu-sans-fonts"},
	{"disk health smart check", "smartmontools nvme-cli"},
	{"hardware info list devices", "lshw pciutils usbutils inxi"},
	{"tree folders show list", "tree"},
	{"automatic updates security", "unattended-upgrades dnf-automatic"},
	{"speed test benchmark load", "apache2-utils httpd-tools wrk sysbench fio"},
	{"container docker", "docker.io podman"},
	{"calendar time zone data", "tzdata"},
	{"python language", "python3 python3-pip python3-venv"},
	{"javascript node language", "nodejs npm"},
	{"java language", "default-jre-headless java-21-openjdk-headless"},
	{"php language", "php-cli php-fpm"},
	{"ruby language", "ruby"},
	{"go language", "golang-go golang"},
}

// plural and common endings are left out, so that “images” finds “image”.
func stem(s string) string {
	for _, e := range []string{"ing", "ers", "er", "es", "s"} {
		if r, ok := strings.CutSuffix(s, e); ok && len(r) >= 4 {
			return strings.TrimSuffix(r, "e")
		}
	}
	return strings.TrimSuffix(s, "e")
}

// byWords finds packages by purpose. All words have to fit, except for a few
// that say nothing.
func byWords(words []string) []string {
	out := []string{}
	words = slices.DeleteFunc(slices.Clone(words), func(w string) bool {
		return slices.Contains([]string{"a", "an", "the", "for", "to", "of", "and", "program", "tool", "software", "app", "with"}, w)
	})
	if len(words) == 0 {
		return out
	}
	for _, x := range wanted {
		have := strings.Fields(x.words)
		if !slices.ContainsFunc(words, func(w string) bool {
			return !slices.ContainsFunc(have, func(h string) bool { return stem(h) == stem(w) || len(w) >= 4 && strings.HasPrefix(h, w) })
		}) {
			out = append(out, strings.Fields(x.names)...)
		}
	}
	return out[:min(len(out), 40)]
}

// newer names the part of NOVA that offers newer versions than the system
// does, for software whose version in a distribution is often years old.
func newer(name string) string {
	for _, x := range []struct {
		where string
		names []string
	}{
		{"runtimes", []string{"nodejs", "npm", "python3", "ruby", "golang-go", "golang", "php", "php-cli", "php-fpm", "default-jre", "default-jre-headless", "default-jdk", "rustc", "cargo", "deno"}},
		{"databases", []string{"postgresql", "postgresql-server", "mariadb-server", "mysql-server", "redis-server", "redis", "mongodb", "mongodb-org"}},
		{"containers", []string{"grafana", "prometheus", "elasticsearch", "rabbitmq-server", "jenkins", "tomcat10"}},
	} {
		if slices.Contains(x.names, name) {
			return x.where
		}
	}
	return ""
}
