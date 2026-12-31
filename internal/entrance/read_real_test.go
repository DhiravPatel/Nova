package entrance

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

// The settings that the packages bring along are understood (DOM-10-T01).
func TestDOM10_T01_PackageDefaults(t *testing.T) {
	root := os.Getenv("NOVA_SERVERS")
	if root == "" {
		home, _ := os.UserHomeDir()
		root = filepath.Join(home, "ws-a", "root")
	}
	files := fstest.MapFS{}
	real := os.DirFS(root)
	fs.WalkDir(real, "etc", func(name string, e fs.DirEntry, err error) error {
		if err == nil && e.Type().IsRegular() {
			if b, err := fs.ReadFile(real, name); err == nil {
				files[name] = &fstest.MapFile{Data: b}
			}
		}
		return nil
	})
	// The links are made when a package is installed.
	link := func(to, from string) {
		if f := files[from]; f != nil {
			files[to] = f
		}
	}
	link("etc/nginx/sites-enabled/default", "etc/nginx/sites-available/default")
	for _, m := range strings.Fields("access_compat alias auth_basic authn_core authn_file authz_core authz_host authz_user autoindex deflate dir env filter mime mpm_event negotiation reqtimeout setenvif socache_shmcb ssl status proxy proxy_http proxy_balancer rewrite headers") {
		link("etc/apache2/mods-enabled/"+m+".load", "etc/apache2/mods-available/"+m+".load")
		link("etc/apache2/mods-enabled/"+m+".conf", "etc/apache2/mods-available/"+m+".conf")
	}
	for _, c := range []string{"charset", "localized-error-pages", "other-vhosts-access-log", "security", "serve-cgi-bin"} {
		link("etc/apache2/conf-enabled/"+c+".conf", "etc/apache2/conf-available/"+c+".conf")
	}
	link("etc/apache2/sites-enabled/000-default.conf", "etc/apache2/sites-available/000-default.conf")
	link("etc/apache2/sites-enabled/default-ssl.conf", "etc/apache2/sites-available/default-ssl.conf")
	for kind, first := range map[string]string{Nginx: "etc/nginx/nginx.conf", Apache: "etc/apache2/apache2.conf", Caddy: "etc/caddy/Caddyfile"} {
		t.Run(kind, func(t *testing.T) {
			if files[first] == nil {
				t.Skip("no settings of a package in " + root)
			}
			l, err := Read(kind, first, files)
			if err != nil || len(l) == 0 {
				t.Fatalf("%v, %d sites", err, len(l))
			}
			for _, f := range l {
				t.Logf("%s:%d ports %v targets %v", f.File, f.Line, f.Ports, f.Targets)
				if f.As == nil {
					t.Errorf("not understood: %+v", *f.Special)
				}
			}
		})
	}
}
