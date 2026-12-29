package logs

import (
	"regexp"
	"strings"
)

// known is a place where a service keeps files of its own. The table is fixed
// in the program: adding sources by hand is LOG-07 (release 1.0).
type known struct {
	id, service, dir string
	name             *regexp.Regexp
}

func n(expr string) *regexp.Regexp { return regexp.MustCompile(`^(` + expr + `)$`) }

var table = []known{
	{"nginx", "nginx.service", "/var/log/nginx", n(`[A-Za-z0-9._-]{0,60}(access|error)\.log`)},
	{"apache", "apache2.service", "/var/log/apache2", n(`[A-Za-z0-9._-]{0,60}(access|error)\.log`)},
	{"httpd", "httpd.service", "/var/log/httpd", n(`[A-Za-z0-9._-]{0,60}(access|error)_log`)},
	{"caddy", "caddy.service", "/var/log/caddy", n(`[A-Za-z0-9._-]{1,60}\.log`)},
	{"haproxy", "haproxy.service", "/var/log", n(`haproxy\.log`)},
	{"mysql", "mysql.service", "/var/log/mysql", n(`error\.log|mysqld?\.log`)},
	{"mariadb", "mariadb.service", "/var/log/mariadb", n(`mariadb\.log`)},
	{"postgresql", "postgresql.service", "/var/log/postgresql", n(`postgresql-[0-9]{1,2}-[A-Za-z0-9_]{1,40}\.log`)},
	{"redis", "redis-server.service", "/var/log/redis", n(`redis(-server)?\.log`)},
	{"mongodb", "mongod.service", "/var/log/mongodb", n(`mongod\.log`)},
	{"php", "php-fpm.service", "/var/log", n(`php[0-9.]{0,4}-fpm\.log`)},
	{"fail2ban", "fail2ban.service", "/var/log", n(`fail2ban\.log`)},
	{"certbot", "certbot.service", "/var/log/letsencrypt", n(`letsencrypt\.log`)},
	{"mail", "postfix.service", "/var/log", n(`mail\.log|maillog`)},
}

// find reads an identity such as "nginx/error.log".
func find(id string) (k known, name string, ok bool) {
	head, name, ok := strings.Cut(id, "/")
	if !ok || strings.HasPrefix(name, ".") {
		return known{}, "", false
	}
	for _, k := range table {
		if k.id == head && k.name.MatchString(name) {
			return k, name, true
		}
	}
	return known{}, "", false
}
