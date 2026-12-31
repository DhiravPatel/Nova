package entrance

import (
	"io/fs"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
)

func tree(files map[string]string) fstest.MapFS {
	f := fstest.MapFS{}
	for name, s := range files {
		f[name] = &fstest.MapFile{Data: []byte(s)}
	}
	return f
}

func readOne(t *testing.T, kind string, files map[string]string, first string) FoundSite {
	t.Helper()
	l, err := Read(kind, first, tree(files))
	if err != nil || len(l) != 1 {
		t.Fatalf("%v, %d sites", err, len(l))
	}
	return l[0]
}

// adopt checks that what Read understood is accepted as a site of NOVA.
func adopt(t *testing.T, f FoundSite) {
	t.Helper()
	if f.As == nil {
		t.Fatalf("not understood: %+v", f.Special)
	}
	s := *f.As
	s.ID = "adopted"
	if len(s.Names) == 0 {
		s.Names = []string{"nameless.example"}
	}
	if err := Check(&State{Version: 1, Oldest: "1.2", Sites: []Site{s}}, Rules{Folders: []string{"/srv", "/var/www"}}); err != nil {
		// The way from http to https of the same name is what NOVA does by itself
		// (Core leaves such a site out), and the page of the package stays there.
		if own := s.Routes[0].Target; own.Kind == Leads && fault.From(err).Code == "DOM-06-E1" || own.Folder == "/usr/share/caddy" {
			return
		}
		t.Fatalf("Check refuses what Read understood: %v\n%+v", err, s)
	}
}

const nginxMain = `user www-data;
events { worker_connections 768; }
http {
	sendfile on; tcp_nopush on; types_hash_max_size 2048;
	include /etc/nginx/mime.types;
	default_type application/octet-stream;
	ssl_protocols TLSv1.2 TLSv1.3;
	map $http_upgrade $connection_upgrade { default upgrade; '' close; }
	log_format x '$remote_addr "{" }';
	access_log /var/log/nginx/access.log;
	gzip on;
	include /etc/nginx/conf.d/*.conf;
	include /etc/nginx/sites-enabled/*;
}
`

const certbot = `
	listen 443 ssl; # managed by Certbot
	listen [::]:443 ssl ipv6only=on; # managed by Certbot
	ssl_certificate /etc/letsencrypt/live/shop.example/fullchain.pem; # managed by Certbot
	ssl_certificate_key /etc/letsencrypt/live/shop.example/privkey.pem; # managed by Certbot
	include /etc/letsencrypt/options-ssl-nginx.conf; # managed by Certbot
	ssl_dhparam /etc/letsencrypt/ssl-dhparams.pem; # managed by Certbot
`

func nginxWith(site string) map[string]string {
	return map[string]string{
		"etc/nginx/nginx.conf":                   nginxMain,
		"etc/nginx/mime.types":                   "types { text/html html htm; }",
		"etc/nginx/proxy_params":                 "proxy_set_header Host $http_host;\nproxy_set_header X-Real-IP $remote_addr;\nproxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;\nproxy_set_header X-Forwarded-Proto $scheme;\n",
		"etc/letsencrypt/options-ssl-nginx.conf": "ssl_session_cache shared:le_nginx_SSL:10m;\nssl_session_timeout 1440m;\nssl_session_tickets off;\nssl_protocols TLSv1.2 TLSv1.3;\nssl_prefer_server_ciphers off;\nssl_ciphers \"ECDHE\";\n",
		"etc/nginx/sites-enabled/.shop.conf.swp": "server { listen 81; }",
		"etc/nginx/sites-enabled/shop":           site,
	}
}

func TestDOM10_T01_Nginx(t *testing.T) {
	f := readOne(t, Nginx, nginxWith(`server {
	server_name shop.example www.shop.example;
	client_max_body_size 20m;
	location / {
		proxy_pass http://127.0.0.1:3000;
		include proxy_params;
		proxy_http_version 1.1;
		proxy_set_header Upgrade $http_upgrade;
		proxy_set_header Connection "upgrade";
	}
	location /api/ { proxy_pass http://pool/; }
	location ^~ /docs/ { alias /srv/docs/; }
	location ~ /\.(?!well-known) { deny all; }`+certbot+`}
upstream pool { server 127.0.0.1:4000 weight=3; server localhost:4001 max_fails=2; keepalive 8; }
`), "/etc/nginx/nginx.conf")
	// The rule about dots stands beside applications: NOVA would pass these names on.
	if f.As != nil || !strings.Contains(f.Special.Text, "location ~") {
		t.Fatalf("%+v %+v", f.As, f.Special)
	}
	f = readOne(t, Nginx, nginxWith(`server {
	server_name shop.example www.shop.example;
	location / { proxy_pass http://127.0.0.1:3000; include proxy_params; }
	location /api/ { proxy_pass http://pool/; }
	location ^~ /docs/ { alias /srv/docs/; }`+certbot+`}
upstream pool { server 127.0.0.1:4000 weight=3; server localhost:4001 max_fails=2; keepalive 8; }
`), "etc/nginx/nginx.conf")
	adopt(t, f)
	if f.File != "/etc/nginx/sites-enabled/shop" || f.Line != 1 || !slices.Equal(f.Names, []string{"shop.example", "www.shop.example"}) || !slices.Equal(f.Ports, []int{443}) ||
		f.Certificate != "/etc/letsencrypt/live/shop.example/fullchain.pem" || f.Key != "/etc/letsencrypt/live/shop.example/privkey.pem" || len(f.Listens) != 0 {
		t.Fatalf("%+v", f)
	}
	for url, want := range map[string]string{
		"https://shop.example/x":        "127.0.0.1:3000 /x",
		"https://shop.example/api/x?y":  "127.0.0.1:4000 /x",
		"https://shop.example/docs/a.x": "/srv/docs/a.x",
	} {
		s := *f.As
		s.ID, s.Certificate = "s", "c"
		a, err := Match(&s, url)
		if err != nil {
			t.Fatal(err)
		}
		got := a.File
		if len(a.Target.Ports) > 0 {
			got = a.Target.Ports[0].at() + " " + strings.SplitN(a.Path, "?", 2)[0]
		}
		if got != want {
			t.Errorf("%s: %q, want %q", url, got, want)
		}
	}
}

func TestDOM10_T01_NginxUnderstood(t *testing.T) {
	for name, site := range map[string]string{
		"default":  "server {\n listen 80 default_server;\n listen [::]:80 default_server;\n root /var/www/html;\n index index.html index.htm index.nginx-debian.html;\n server_name _;\n location / {\n try_files $uri $uri/ =404;\n }\n}",
		"plain":    "server { listen 80; server_name old.example; root /srv/enttest/old; index index.html; }",
		"whole":    "server { listen 80; server_name a.example; root /srv/a; location / { try_files $uri $uri/ /index.html; } location ~ /\\.ht { deny all; } }",
		"quiet":    "server { listen 80; server_name a.example; root /srv/a; location = /favicon.ico { access_log off; log_not_found off; } }",
		"package":  "server { listen 80; server_name localhost; location / { root /srv/html; index index.html index.htm; } error_page 500 502 503 504 /50x.html; location = /50x.html { root /srv/html; } }",
		"to https": "server { listen 80; server_name a.example; return 301 https://$host$request_uri; }",
		"certbot":  "server {\n if ($host = www.a.example) {\n return 301 https://$host$request_uri;\n } # managed by Certbot\n if ($host = a.example) { return 301 https://$host$request_uri; }\n listen 80; server_name a.example www.a.example; return 404; # managed by Certbot\n}",
		"proof":    "server { listen 80; server_name a.example; location /.well-known/acme-challenge/ { root /srv/acme; } location / { proxy_pass http://localhost:8080/; } }",
		"quoted":   "server { listen 80; server_name \"a.example\"; root '/srv/a b'; }",
	} {
		t.Run(name, func(t *testing.T) { adopt(t, readOne(t, Nginx, nginxWith(site), "etc/nginx/nginx.conf")) })
	}
}

// Whatever NOVA would do in another way has to be named (DOM-10-E1).
func TestDOM10_E1_NginxSpecial(t *testing.T) {
	for want, in := range map[string]string{
		"auth_basic Private":                        "auth_basic Private; auth_basic_user_file /etc/nginx/htpasswd; location / { proxy_pass http://127.0.0.1:3000; }",
		"allow 10.0.0.0/8":                          "location / { allow 10.0.0.0/8; deny all; proxy_pass http://127.0.0.1:3000; }",
		"fastcgi_pass unix:/run/php/php.sock":       `root /srv/a; location ~ \.php$ { fastcgi_pass unix:/run/php/php.sock; }`,
		`location ~ \.php$`:                         `root /srv/a; location ~ \.php$ { proxy_pass http://127.0.0.1:9; }`,
		"rewrite ^/a /b last":                       "root /srv/a; rewrite ^/a /b last;",
		"proxy_pass http://10.example:80":           "location / { proxy_pass http://10.example:80; }",
		"proxy_pass http://127.0.0.1:3000/v1/":      "location /api/ { proxy_pass http://127.0.0.1:3000/v1/; } root /srv/a;",
		"proxy_pass http://$host":                   "location / { proxy_pass http://$host; }",
		"proxy_pass https://127.0.0.1:3000":         "location / { proxy_pass https://127.0.0.1:3000; }",
		"listen 8080":                               "listen 8080; root /srv/a;",
		"location = /x":                             "location = /x { } location / { proxy_pass http://127.0.0.1:3000; }",
		"if ($request_method = POST)":               "root /srv/a; if ($request_method = POST) { return 405; }",
		"include /etc/nginx/gone.conf":              "root /srv/a; include /etc/nginx/gone.conf;",
		"ssl_client_certificate /x":                 "root /srv/a; ssl_client_certificate /x;",
		"location /admin":                           "root /srv/a; location /admin { deny all; }",
		"return 410":                                "return 410;",
		"index index.php index.html":                "root /srv/a; index index.php index.html;",
		"proxy_set_header Authorization [hidden]":   `location / { proxy_pass http://127.0.0.1:3000; proxy_set_header Authorization "Basic QWxhZGRpbjpvcGVu"; }`,
		"proxy_set_header X-Api-Key [hidden]":       `location / { proxy_pass http://127.0.0.1:3000; proxy_set_header X-Api-Key hunter2; }`,
		"proxy_pass http://[hidden]@127.0.0.1:3000": `location / { proxy_pass http://me:hunter2@127.0.0.1:3000; }`,
	} {
		f := readOne(t, Nginx, nginxWith("server {\nserver_name a.example;\n"+in+"\n}"), "etc/nginx/nginx.conf")
		if f.As != nil || f.Special == nil {
			t.Errorf("%s: understood as %+v", want, f.As)
		} else if f.Special.Text != want || f.Special.File != "/etc/nginx/sites-enabled/shop" || f.Special.Line != 3 {
			t.Errorf("got %+v, want %q", *f.Special, want)
		}
	}
	// try_files of the server does not reach into a location.
	f := readOne(t, Nginx, nginxWith("server { server_name a.example; root /srv/a; try_files $uri /index.html; location / { index index.html; } }"), "etc/nginx/nginx.conf")
	if f.As == nil || f.As.Routes[0].Target.Whole {
		t.Errorf("%+v %+v", f.As, f.Special)
	}
	// A rule above all sites concerns each one.
	files := nginxWith("server { server_name a.example; root /srv/a; }")
	files["etc/nginx/conf.d/deny.conf"] = "deny 1.2.3.4;"
	if f := readOne(t, Nginx, files, "etc/nginx/nginx.conf"); f.As != nil || f.Special.File != "/etc/nginx/conf.d/deny.conf" {
		t.Errorf("%+v", f)
	}
}

func TestDOM10_T01_Listens(t *testing.T) {
	want := []string{"192.0.2.7:443", "[2001:db8::1]:443"}
	for kind, files := range map[string]map[string]string{
		Nginx:  {"x": "http { server { listen 192.0.2.7:443 ssl; listen [2001:db8::1]:443 ssl; listen *:80; server_name a.example; root /srv/a; } }"},
		Apache: {"x": "<VirtualHost 192.0.2.7:443 [2001:db8::1]:443 *:80>\nServerName a.example\nSSLEngine on\nDocumentRoot /srv/a\n</VirtualHost>"},
		Caddy:  {"x": "a.example:443 {\n bind 192.0.2.7 [2001:db8::1]\n root * /srv/a\n file_server\n}"},
	} {
		if f := readOne(t, kind, files, "x"); !slices.Equal(f.Listens, want) {
			t.Errorf("%s: %q", kind, f.Listens)
		} else {
			adopt(t, f)
		}
	}
}

const apacheMain = `DefaultRuntimeDir ${APACHE_RUN_DIR}
Timeout 300
User ${APACHE_RUN_USER}
AccessFileName .htaccess
IncludeOptional mods-enabled/*.load
IncludeOptional mods-enabled/*.conf
Include ports.conf
<Directory />
	Options FollowSymLinks
	AllowOverride None
	Require all denied
</Directory>
<Directory /var/www/>
	Options Indexes FollowSymLinks
	AllowOverride None
	Require all granted
</Directory>
<FilesMatch "^\.ht">
	Require all denied
</FilesMatch>
LogFormat "%h %l \"%r\"" common
IncludeOptional conf-enabled/*.conf
IncludeOptional sites-enabled/*.conf
`

func apacheWith(site string) map[string]string {
	return map[string]string{
		"etc/apache2/apache2.conf":                apacheMain,
		"etc/apache2/ports.conf":                  "Listen 80\n<IfModule ssl_module>\n\tListen 443\n</IfModule>\n",
		"etc/apache2/mods-enabled/ssl.load":       "LoadModule ssl_module /usr/lib/apache2/modules/mod_ssl.so",
		"etc/apache2/mods-enabled/alias.load":     "LoadModule alias_module /usr/lib/apache2/modules/mod_alias.so",
		"etc/apache2/mods-enabled/alias.conf":     "<IfModule alias_module>\n\tAlias /icons/ \"/usr/share/apache2/icons/\"\n\t<Directory \"/usr/share/apache2/icons\">\n\t\tOptions FollowSymlinks\n\t\tAllowOverride None\n\t\tRequire all granted\n\t</Directory>\n</IfModule>",
		"etc/apache2/conf-enabled/cgi.conf":       "<IfModule mod_alias.c>\n<IfModule mod_cgi.c>\nDefine ENABLE_USR_LIB_CGI_BIN\n</IfModule>\n<IfDefine ENABLE_USR_LIB_CGI_BIN>\nScriptAlias /cgi-bin/ /usr/lib/cgi-bin/\n</IfDefine>\n</IfModule>",
		"etc/letsencrypt/options-ssl-apache.conf": "SSLEngine on\nSSLProtocol all -SSLv2 -SSLv3\nSSLCipherSuite ECDHE\nSSLHonorCipherOrder off\nSSLSessionTickets off\nSSLOptions +StrictRequire\n",
		"etc/apache2/sites-enabled/a.conf":        site,
	}
}

func TestDOM10_T01_Apache(t *testing.T) {
	for name, in := range map[string]string{
		"default":  "<VirtualHost *:80>\n\tServerAdmin webmaster@localhost\n\tDocumentRoot /var/www/html\n\tErrorLog ${APACHE_LOG_DIR}/error.log\n\tCustomLog ${APACHE_LOG_DIR}/access.log combined\n</VirtualHost>",
		"folder":   "<VirtualHost *:80>\nServerName old.example\nDocumentRoot /srv/enttest/old\n<Directory /srv/enttest/old>\nRequire all granted\n</Directory>\n</VirtualHost>",
		"certbot":  "<IfModule mod_ssl.c>\n<VirtualHost *:443>\nServerName a.example\nServerAlias www.a.example\nProxyPreserveHost On\nProxyPass /.well-known/acme-challenge/ !\nProxyPass /api/ http://127.0.0.1:4000/\nProxyPass / http://127.0.0.1:3000/ timeout=60\nProxyPassReverse / http://127.0.0.1:3000/\nRequestHeader set X-Forwarded-Proto \"https\"\nRewriteEngine on\nRewriteCond %{HTTP:Upgrade} websocket [NC]\nRewriteCond %{HTTP:Connection} upgrade [NC]\nRewriteRule ^/?(.*) \"ws://127.0.0.1:3000/$1\" [P,L]\nSSLCertificateFile /etc/letsencrypt/live/a/fullchain.pem\nSSLCertificateKeyFile /etc/letsencrypt/live/a/privkey.pem\nInclude /etc/letsencrypt/options-ssl-apache.conf\n</VirtualHost>\n</IfModule>",
		"to https": "<VirtualHost *:80>\nServerName a.example\nServerAlias www.a.example\nDocumentRoot /var/www/html\nRewriteEngine on\nRewriteCond %{SERVER_NAME} =a.example [OR]\nRewriteCond %{SERVER_NAME} =www.a.example\nRewriteRule ^ https://%{SERVER_NAME}%{REQUEST_URI} [END,NE,R=permanent]\n</VirtualHost>",
		"redirect": "<VirtualHost *:80>\nServerName a.example\nRedirect permanent / https://a.example/\n</VirtualHost>",
		"balancer": "<Proxy balancer://app>\nBalancerMember http://127.0.0.1:3000 loadfactor=2\nBalancerMember http://127.0.0.1:3001\nProxySet lbmethod=byrequests\n</Proxy>\n<VirtualHost *:80>\nServerName a.example\nProxyPass /static !\nAlias /static /var/www/static\nProxyPass / balancer://app/\n</VirtualHost>",
		"location": "<VirtualHost *:80>\nServerName a.example\n<Location />\nProxyPass http://localhost:3000/\nProxyPassReverse http://localhost:3000/\n</Location>\n</VirtualHost>",
	} {
		t.Run(name, func(t *testing.T) { adopt(t, readOne(t, Apache, apacheWith(in), "/etc/apache2/apache2.conf")) })
	}
	f := readOne(t, Apache, apacheWith("<VirtualHost *:443>\nServerName https://a.example:443\nSSLEngine on\nSSLCertificateFile c.pem\nSSLCertificateKeyFile /k.pem\nDocumentRoot /var/www/a\n</VirtualHost>"), "etc/apache2/apache2.conf")
	if f.Certificate != "/etc/apache2/c.pem" || f.Key != "/k.pem" || !slices.Equal(f.Names, []string{"a.example"}) {
		t.Fatalf("%+v", f)
	}
	// Red Hat: no site at all, only the main settings.
	adopt(t, readOne(t, Apache, map[string]string{"etc/httpd/conf/httpd.conf": "ServerRoot \"/etc/httpd\"\nListen 80\nInclude conf.modules.d/*.conf\n<Directory />\nAllowOverride none\nRequire all denied\n</Directory>\nDocumentRoot \"/var/www/html\"\n<Directory \"/var/www\">\nAllowOverride None\nRequire all granted\n</Directory>\n<IfModule dir_module>\nDirectoryIndex index.html\n</IfModule>\n"}, "etc/httpd/conf/httpd.conf"))
}

func TestDOM10_E1_ApacheSpecial(t *testing.T) {
	for want, in := range map[string]string{
		"AllowOverride All":                                      "DocumentRoot /var/www/a\n<Directory /var/www/a>\nAllowOverride All\n</Directory>",
		"Require ip 10.0.0.0/8":                                  "DocumentRoot /var/www/a\n<Directory /var/www/a>\nRequire ip 10.0.0.0/8\n</Directory>",
		"Require all denied":                                     "DocumentRoot /srv/closed",
		"SetHandler proxy:unix:/run/php.sock":                    "DocumentRoot /var/www/a\nSetHandler proxy:unix:/run/php.sock",
		"Header set X-A b":                                       "DocumentRoot /var/www/a\nHeader set X-A b",
		"ProxyPass /api http://127.0.0.1:2":                      "ProxyPass / http://127.0.0.1:1/\nProxyPass /api http://127.0.0.1:2",
		"ProxyPass / http://127.0.0.1:1":                         "ProxyPass / http://127.0.0.1:1",
		"ProxyPass / http://127.0.0.1:1/ stickysession=[hidden]": "ProxyPass / http://127.0.0.1:1/ stickysession=JSESSIONID",
		"RewriteRule ^/a$ /b [L]":                                "DocumentRoot /var/www/a\nRewriteEngine on\nRewriteRule ^/a$ /b [L]",
		"Redirect /a https://b.example/":                         "DocumentRoot /var/www/a\nRedirect /a https://b.example/",
		"RequestHeader set Authorization [hidden]":               "ProxyPass / http://127.0.0.1:1/\nRequestHeader set Authorization \"Basic abc\"",
		"DocumentRoot ${WHERE}/a":                                "DocumentRoot ${WHERE}/a",
		"Location /private":                                      "ProxyPass / http://127.0.0.1:1/\n<Location /private>\nRequire ip 10.0.0.1\n</Location>",
	} {
		f := readOne(t, Apache, apacheWith("<VirtualHost *:80>\nServerName a.example\n"+in+"\n</VirtualHost>"), "etc/apache2/apache2.conf")
		if f.As != nil || f.Special == nil {
			t.Errorf("%s: understood as %+v", want, f.As)
		} else if !strings.EqualFold(f.Special.Text, want) {
			t.Errorf("got %+v, want %q", *f.Special, want)
		}
	}
	// With PHP the files are programs, and NOVA would show their text.
	files := apacheWith("<VirtualHost *:80>\nDocumentRoot /var/www/a\n</VirtualHost>")
	files["etc/apache2/mods-enabled/php.conf"] = "<FilesMatch \".+\\.ph(?:ar|p|tml)$\">\nSetHandler application/x-httpd-php\n</FilesMatch>"
	if f := readOne(t, Apache, files, "etc/apache2/apache2.conf"); f.As != nil {
		t.Error("a site with PHP counts as plain files")
	}
}

func TestDOM10_T01_Caddy(t *testing.T) {
	for name, in := range map[string]string{
		"default": "# comment\n:80 {\n\troot * /usr/share/caddy\n\tfile_server\n\t# reverse_proxy localhost:8080\n}",
		"two":     "http://old.example, :80 {\n root * /srv/enttest/old\n file_server\n}",
		"bare":    "a.example\nreverse_proxy localhost:3000",
		"full":    "{\n\temail me@a.example\n}\n(app) {\n\treverse_proxy {args[0]} {\n\t\theader_up X-Real-IP {remote_host}\n\t}\n\tencode zstd gzip\n}\na.example,\nwww.a.example {\n\thandle_path /api/* {\n\t\treverse_proxy 127.0.0.1:4000 127.0.0.1:4001\n\t}\n\thandle {\n\t\timport app :3000\n\t}\n}",
		"whole":   "a.example {\n\troot * /srv/a\n\ttry_files {path} /index.html\n\tfile_server\n}",
		"redir":   "www.a.example {\n\tredir https://a.example{uri} permanent\n}",
		"mixed":   "a.example {\n\troot * /srv/a\n\treverse_proxy /api/* localhost:3000\n\tfile_server\n\ttls /c.pem /k.pem\n}",
	} {
		t.Run(name, func(t *testing.T) {
			adopt(t, readOne(t, Caddy, map[string]string{"etc/caddy/Caddyfile": in}, "/etc/caddy/Caddyfile"))
		})
	}
	l, err := Read(Caddy, "etc/caddy/Caddyfile", tree(map[string]string{
		"etc/caddy/Caddyfile": "import sites/*\n",
		"etc/caddy/sites/a":   "a.example {\n tls c.pem k.pem\n reverse_proxy localhost:3000\n}\n",
		"etc/caddy/sites/b":   "b.example {\n respond \"hi {\" 200\n}\n",
	}))
	if err != nil || len(l) != 2 || l[0].File != "/etc/caddy/sites/a" || l[0].Certificate != "/etc/caddy/c.pem" || l[0].Key != "/etc/caddy/k.pem" || !slices.Equal(l[0].Ports, []int{80, 443}) || l[1].As != nil || l[1].Special.Line != 2 {
		t.Fatalf("%v %+v", err, l)
	}
}

func TestDOM10_E1_CaddySpecial(t *testing.T) {
	for want, in := range map[string]string{
		"basic_auth":                        "basic_auth {\n me $2a$14$abcdefghijklmnopqrstuv\n}\nreverse_proxy localhost:3000",
		"reverse_proxy app:3000":            "reverse_proxy app:3000",
		"php_fastcgi unix//run/php.sock":    "root * /srv/a\nphp_fastcgi unix//run/php.sock\nfile_server",
		"header X-A b":                      "header X-A b\nreverse_proxy localhost:3000",
		"reverse_proxy @api localhost:3000": "@api path /api/*\nreverse_proxy @api localhost:3000",
		"reverse_proxy /api localhost:3000": "root * /srv/a\nfile_server\nreverse_proxy /api localhost:3000",
		"tls internal":                      "tls internal\nreverse_proxy localhost:3000",
		"header_up X-Token [hidden]":        "reverse_proxy localhost:3000 {\n header_up X-Token hunter2\n}",
		"a.example":                         "handle /api* {\n reverse_proxy localhost:1\n}\nreverse_proxy /api/v2/* localhost:2\nreverse_proxy localhost:3",
	} {
		f := readOne(t, Caddy, map[string]string{"C": "a.example {\n" + in + "\n}"}, "C")
		if f.As != nil || f.Special == nil {
			t.Errorf("%s: understood as %+v", want, f.As)
		} else if f.Special.Text != want && want != "reverse_proxy @api localhost:3000" {
			t.Errorf("got %+v, want %q", *f.Special, want)
		}
	}
}

// Files of others may be anything: loops, bombs, thousands of files.
func TestDOM10_T02_Hostile(t *testing.T) {
	deep := strings.Repeat("a {\n", 100_000)
	many := map[string]string{"x": "http { include s/*; }"}
	for i := range maxFiles + 10 {
		many["s/"+strconv.Itoa(i)] = "server { }"
	}
	for name, files := range map[string]map[string]string{
		"loop":     {"x": "http { include x; server { include y; } }\n", "y": "include y; include x;"},
		"doubling": {"x": "include a a\ninclude a\ninclude a\nimport a\nimport a\n", "a": "include b\ninclude b\nimport b\nimport b\n", "b": "include c\ninclude c\nimport c\nimport c\n", "c": strings.Repeat("server { }\n", 1000)},
		"snippets": {"x": "(a) {\n" + strings.Repeat("x y\n", 100) + "}\n(b) {\n" + strings.Repeat("import a\n", 100) + "}\n(c) {\n" + strings.Repeat("import b\n", 100) + "}\n" + strings.Repeat("import c\n", 100)},
		"self":     {"x": "(a) {\nimport a\nimport a\n}\nimport a\n"},
		"deep":     {"x": deep},
		"sections": {"x": strings.Repeat("<a>\n", 100_000)},
		"many":     many,
		"huge":     {"x": strings.Repeat("a;", maxFile)},
		"define":   {"x": "Define a aaaaaaaaaa\n" + strings.Repeat("Define a ${a}${a}${a}${a}\n", 60) + "ServerName ${a}"},
	} {
		for _, kind := range []string{Nginx, Apache, Caddy} {
			start := time.Now()
			Read(kind, "x", tree(files))
			if d := time.Since(start); d > 5*time.Second {
				t.Errorf("%s, %s: %v", name, kind, d)
			}
		}
	}
	if _, err := Read(Nginx, "x", tree(many)); err == nil {
		t.Error("too many files are accepted")
	}
	if _, err := Read(Nginx, "../../etc/passwd", fstest.MapFS{}); err == nil {
		t.Error("a missing file is accepted")
	}
	if _, err := Read(Nginx, "d", fstest.MapFS{"d": {Mode: fs.ModeNamedPipe}}); err == nil {
		t.Error("a pipe is opened")
	}
}

// Nothing makes Read panic, and all that it understands passes Check.
func FuzzRead(f *testing.F) {
	kinds := []string{Nginx, Apache, Caddy}
	for _, s := range []string{
		"http { server { listen 80; server_name a.example; location /a/ { proxy_pass http://127.0.0.1:3000/; } root /srv/a; } }",
		"<VirtualHost *:80>\nServerName a.example\nProxyPass /a http://127.0.0.1:3000\nDocumentRoot /srv/a\n</VirtualHost>",
		"<VirtualHost *:80>\nServerName a.example\nRewriteEngine on\nRewriteRule ^ https://%{SERVER_NAME}%{REQUEST_URI} [R=301]\nRedirect / https://b.example/\n</VirtualHost>",
		"a.example {\n handle /a* {\n reverse_proxy localhost:3000\n }\n root * /srv\n file_server\n try_files {path} /index.html\n}",
		"(a) {\n import x {args[0]}\n}\nimport a b\nx <<E\nE\n",
	} {
		for k := range kinds {
			f.Add(k, s)
		}
	}
	f.Fuzz(func(t *testing.T, k int, s string) {
		l, err := Read(kinds[uint(k)%3], "x", tree(map[string]string{"x": s}))
		if err != nil {
			return
		}
		for i, found := range l {
			if (found.As == nil) == (found.Special == nil) {
				t.Fatalf("either understood or special: %+v", found)
			}
			if found.As == nil || len(found.As.Names) == 0 {
				continue
			}
			site := *found.As
			site.ID = "s" + strconv.Itoa(i)
			err := Check(&State{Version: 1, Oldest: "1.2", Sites: []Site{site}}, Rules{Folders: []string{"/"}})
			if err != nil && fault.From(err).Code != "DOM-06-E1" && !strings.Contains(err.Error(), "folder") && !strings.Contains(err.Error(), "Folder") {
				t.Fatalf("%v\n%+v", err, site)
			}
		}
	})
}
