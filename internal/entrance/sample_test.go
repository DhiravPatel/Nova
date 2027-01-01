package entrance

import "path/filepath"

// releaseFolder below the folders of a test looks like one of an account.
const releaseFolder = "home/.local/share/nova/releases/shop12345678/release12345"

// sample is a state with everything in it. dir holds the folders "shop" and "docs".
func sample(dir string, gate bool) *State {
	one := func(port int) Target {
		return Target{Kind: Ports, Ports: []Backend{{Address: "127.0.0.1", Port: port, Weight: 1}}}
	}
	folder := func(name string, whole bool) Target {
		return Target{Kind: Folder, Folder: filepath.Join(dir, name), Whole: whole}
	}
	s := &State{
		Version: 42, Oldest: TLS12,
		Traffic: &Traffic{Port: 18500, Key: "key-of-the-reports-1", Visitors: Shortened},
		Sites: []Site{
			{ID: "shop", Names: []string{"shop.example", "www.shop.example"}, ToMain: true, Certificate: "c1", Headers: HeadersBasic, Record: true,
				Routes: []Route{
					{ID: "all", Path: "/", Target: one(18101)},
					{ID: "api", Path: "/api", Strip: true, Target: one(18102)},
					{ID: "admin", Path: "/api/admin", Target: one(18103)},
					{ID: "pdf", Path: "/files/*.pdf", Target: one(18104)},
					{ID: "files", Path: "/files", Target: folder("shop", false)},
					{ID: "docs", Path: "/docs", Strip: true, Target: folder("docs", true)},
					{ID: "ümläut", Path: "/über uns", Strip: true, Target: one(18102)},
					{ID: "away", Path: "/away", Target: Target{Kind: Leads, To: "https://other.example/x/{rest}", Permanent: true}},
					{ID: "mix", Path: "/mix", Target: Target{Kind: Ports, Ports: []Backend{{"127.0.0.1", 18101, 30}, {"127.0.0.1", 18103, 10}}}},
				},
				Redirects: []Redirect{
					{From: "/old", To: "/new"},
					{From: "/Old", To: "/New", Permanent: true},
					{From: "/old/page.html", To: "https://other.example/p?x=1"},
					{From: "/caf%C3%A9 bar", To: "/caf%C3%A9-bar%2Fx?y=2", Permanent: true},
					{From: "/a/very/long/path/that/needs/more/than/one/step/in/the/tables/of/nginx/index.php", To: "/short"},
					{From: "/a/very/long/path/that/needs/mor", To: "/exact32"},
					{From: "/blog/*", To: "https://blog.example/{rest}", Permanent: true},
					{From: "/blog/2012/*", To: "/archive/{rest}?old=1"},
					{From: "/gone*", To: "/sorry"},
				}},
			{ID: "two", Names: []string{"two.example", "zwei.example", "a-very-long-name-that-does-not-fit-into-the-table-of-nginx.two.example"}, Certificate: "c1", Headers: HeadersStrict,
				Routes: []Route{{ID: "app", Path: "/app", Target: one(18101)}, {ID: "end", Path: "/x/*/end", Target: one(18102)}}, Redirects: []Redirect{{From: "/*", To: "https://shop.example/{rest}"}}},
			{ID: "none", Names: []string{"none.example"}, Headers: HeadersOff, Routes: []Route{{ID: "r", Path: "/", Target: one(18101)}}},
			{ID: "rest", Names: []string{"rest.example"}, Certificate: "c1", Headers: HeadersOff, Notice: &Notice{Title: "Back “soon” <b>", Text: "We're working {on} it: $5 \\ 100 %\nThanks & bye", Retry: 600},
				Routes: []Route{{ID: "r", Path: "/", Target: one(18101)}}},
		},
	}
	s.Sites[0].Routes[6].ID = "ueber"
	if gate {
		s.Sites = append(s.Sites, Site{ID: "tool", Names: []string{"tool.example"}, Certificate: "c1", Headers: HeadersOff, Record: true,
			Gate: &Gate{Open: []string{"/hooks", "/pub/*.js"}, PassName: true},
			Routes: []Route{{ID: "app", Path: "/", Target: one(18101)}, {ID: "sub", Path: "/hooks/admin", Target: one(18102)}, {ID: "f", Path: "/f", Strip: true, Target: folder("shop", false)},
				{ID: "go", Path: "/go", Target: Target{Kind: Leads, To: "/app"}}},
			Redirects: []Redirect{{From: "/was", To: "/is"}, {From: "/hooks/old/*", To: "/hooks/{rest}"}}})
		s.Sites = append(s.Sites, Site{ID: "quiet", Names: []string{"quiet.example"}, Certificate: "c1", Headers: HeadersOff,
			Gate: &Gate{Open: []string{}}, Routes: []Route{{ID: "app", Path: "/app", Target: one(18101)}}})
	}
	built := func(whole bool) Target {
		return Target{Kind: Folder, Folder: filepath.Join(dir, releaseFolder), Release: true, Whole: whole, Assets: []string{"assets", "a b"}}
	}
	soon := &Notice{Title: "Soon “<b>”", Text: "Say \"{ok}\" for $5 \\ 100 %\nüber 😀", Until: "2031-02-03T04:05:06Z"}
	team := *soon
	team.People = gate
	s.Sites = append(s.Sites, Site{ID: "rel", Names: []string{"rel.example"}, Certificate: "c1", Headers: HeadersBasic, Hooks: true, Record: true,
		Routes: []Route{
			{ID: "all", Path: "/", Target: Target{Kind: Ports, Sticky: true, Ports: []Backend{{"127.0.0.1", 18101, 9}, {"127.0.0.1", 18103, 1}}}},
			{ID: "one", Path: "/one", Strip: true, Target: built(true)},
			{ID: "many", Path: "/many", Strip: true, Target: built(false)},
			{ID: "soon", Path: "/soon", Target: one(18102), Notice: soon},
			{ID: "but", Path: "/soon/but", Target: one(18104)},
			{ID: "team", Path: "/team", Strip: true, Target: one(18102), Notice: &team},
			{ID: "shut", Path: "/shut", Target: Target{Kind: Gone}},
		},
		Redirects: []Redirect{{From: "/soon/old", To: "/x"}, {From: "/team/old", To: "/x"}}})
	return s
}
