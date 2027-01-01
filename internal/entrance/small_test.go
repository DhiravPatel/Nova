package entrance

import (
	"path/filepath"
	"testing"
)

// A web server refuses a setting that names something no other setting makes.
// One large state never shows that, so each part of it stands alone here: with
// and without reports, and in front of an address that still waits.
func TestDOM01_SmallStates(t *testing.T) {
	dir := folders(t)
	app := Target{Kind: Ports, Ports: []Backend{{Address: "127.0.0.1", Port: 18101, Weight: 1}}}
	states := map[string]func(*Site){
		"no site": nil,
		"waiting": func(x *Site) { x.Certificate = "" },
		"plain":   func(*Site) {},
		"names":   func(x *Site) { x.Names, x.ToMain = append(x.Names, "www.one.example"), true },
		"gate":    func(x *Site) { x.Gate = &Gate{Open: []string{}} },
		"open":    func(x *Site) { x.Gate = &Gate{Open: []string{"/hook"}, PassName: true} },
		"folder":  func(x *Site) { x.Routes[0].Target = Target{Kind: Folder, Folder: filepath.Join(dir, "shop")} },
		"leads":   func(x *Site) { x.Routes[0].Target = Target{Kind: Leads, To: "https://two.example/{rest}"} },
		"strip":   func(x *Site) { x.Routes[0].Path, x.Routes[0].Strip = "/api", true },
		"pattern": func(x *Site) { x.Routes[0].Path = "/*.pdf" },
		"spread": func(x *Site) {
			x.Routes[0].Target.Ports = append(x.Routes[0].Target.Ports, Backend{"127.0.0.1", 18102, 3})
		},
		"redirect": func(x *Site) { x.Redirects = []Redirect{{From: "/old", To: "/new"}} },
		"notice":   func(x *Site) { x.Notice = &Notice{Title: "Soon", Text: "Back at noon"} },
		"sticky": func(x *Site) {
			x.Routes[0].Target.Ports = append(x.Routes[0].Target.Ports, Backend{"127.0.0.1", 18102, 3})
			x.Routes[0].Target.Sticky = true
		},
		"release": func(x *Site) {
			x.Routes[0].Target = Target{Kind: Folder, Folder: filepath.Join(dir, releaseFolder), Release: true}
		},
		"assets": func(x *Site) {
			x.Routes[0].Target = Target{Kind: Folder, Folder: filepath.Join(dir, releaseFolder), Release: true, Whole: true, Assets: []string{"assets"}}
		},
		"soon":                  func(x *Site) { x.Routes[0].Notice = &Notice{Title: "Soon"} },
		"team":                  func(x *Site) { x.Routes[0].Notice = &Notice{Title: "Soon", People: true} },
		"hooks":                 func(x *Site) { x.Hooks = true },
		"hooks behind a notice": func(x *Site) { x.Hooks, x.Notice = true, &Notice{Title: "Soon"} },
		"gone":                  func(x *Site) { x.Routes[0].Target = Target{Kind: Gone} },
		"empty":                 func(x *Site) { x.Routes = []Route{} },
	}
	for _, kind := range kinds {
		for name, change := range states {
			for _, how := range []string{"", ", reports", ", reports of nobody"} {
				t.Run(kind+"/"+name+how, func(t *testing.T) {
					s := &State{Version: 7, Oldest: TLS12, Sites: []Site{}}
					if how != "" {
						s.Traffic = &Traffic{Port: 18500, Key: "key-of-the-reports-1", Visitors: Shortened}
					}
					if change != nil {
						x := Site{ID: "one", Names: []string{"one.example"}, Certificate: "c1", Headers: HeadersBasic, Record: how == ", reports", Redirects: []Redirect{},
							Routes: []Route{{ID: "all", Path: "/", Target: app}}}
						x.Routes[0].Target.Ports = append([]Backend{}, app.Ports...)
						change(&x)
						if kind == Apache && x.Gate != nil {
							t.Skip("Apache has no gate")
						}
						s.Sites = append(s.Sites, x)
					}
					bring(t, kind, s, t.TempDir())
				})
			}
		}
	}
}
