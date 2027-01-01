package fil

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/nova-desktop/nova/internal/accounts"
)

func machine() accounts.Reader {
	file := func(s string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(s)} }
	return accounts.Reader{FS: fstest.MapFS{
		"etc/passwd": file("root:x:0:0::/root:/bin/bash\nada:x:1000:1000::/home/ada:/bin/bash\nbea:x:1001:1001::/home/bea:/bin/bash\nlima:x:501:1000::/home/lima:/bin/bash\nwww-data:x:33:33::/var/www:/usr/sbin/nologin\n"),
		"etc/group":  file("root:x:0:\nsudo:x:27:ada\nada:x:1000:\nbea:x:1001:\n"),
		"etc/shells": file("/bin/bash\n"),
	}}
}

// rule writes one rule in the words of cvtsudoers.
func rule(user, as, cmnds string) string {
	if as != "" {
		as = `"runasusers":[` + as + `],`
	}
	return `{"User_List":[` + user + `],"Host_List":[{"hostname":"ALL"}],"Cmnd_Specs":[{` + as + `"Commands":[` + cmnds + `]}]}`
}

func TestFIL13_T04_RulesOfSudo(t *testing.T) {
	const every, some, never = `{"command":"ALL"}`, `{"command":"/usr/bin/id"}`, `{"command":"ALL","negated":true}`
	const anybody = `{"username":"ALL"}`
	root, group := rule(`{"username":"root"}`, anybody, every), rule(`{"usergroup":"sudo"}`, anybody, every)
	ada := `{"username":"ada"}`
	for _, c := range []struct {
		name  string
		rules []string
		ok    bool
	}{
		{"as installed", []string{root, group}, true},
		{"by name, as root by default", []string{root, rule(ada, "", every)}, true},
		{"by number", []string{root, rule(`{"userid":1001}`, `{"username":"root"}`, every)}, true},
		{"everybody", []string{rule(anybody, anybody, every)}, true},
		{"no rules", nil, false},
		{"no rule for root", []string{group}, false},
		{"only root", []string{root}, false},
		{"only some commands", []string{root, rule(ada, anybody, some)}, false},
		{"only as another account", []string{root, rule(ada, `{"username":"www-data"}`, every)}, false},
		{"not as root", []string{root, rule(ada, anybody+`,{"username":"root","negated":true}`, every)}, false},
		{"a group without members", []string{root, rule(`{"usergroup":"wheel"}`, anybody, every)}, false},
		{"an account that is missing", []string{root, rule(`{"username":"gone"}`, anybody, every)}, false},
		{"an account of the system", []string{root, rule(`{"username":"www-data"}`, anybody, every)}, false},
		{"an account with an unusual number", []string{root, rule(`{"username":"lima"}`, anybody, every)}, false},
		{"a net group", []string{root, rule(`{"netgroup":"staff"}`, anybody, every)}, false},
		{"taken back later", []string{root, group, rule(ada, anybody, never)}, false},
		{"root taken back later", []string{root, group, rule(`{"username":"root"}`, anybody, never)}, false},
		{"taken from a net group later", []string{root, group, rule(`{"netgroup":"staff"}`, anybody, never)}, false},
		{"everybody but", []string{root, rule(anybody+`,{"usergroup":"sudo","negated":true},{"username":"bea","negated":true}`, anybody, every)}, false},
		{"all but a shell", []string{root, rule(ada, anybody, every+`,{"command":"/bin/sh","negated":true}`)}, false},
		{"another server", []string{root, strings.Replace(group, `"hostname":"ALL"`, `"hostname":"other"`, 1)}, false},
		{"until yesterday", []string{root, strings.Replace(group, `"Commands"`, `"Options":[{"notafter":"20200101000000Z"}],"Commands"`, 1)}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, err := readSudoers("a warning\n"+`{"User_Specs":[`+strings.Join(c.rules, ",")+`]}`, machine())
			if err != nil {
				t.Fatal(err)
			}
			// What was there before must not make a difference.
			for _, before := range []*sudoers{{}, {root: true, people: []string{"ada"}}} {
				if err := sudoKeeps(before, s); (err == nil) != c.ok || err != nil && code(err) != "FIL-LOCKOUT" {
					t.Errorf("%+v: %v", s, err)
				}
			}
		})
	}
	// The password of an account that may have none.
	s, err := readSudoers(`{"Defaults":[{"Options":[{"targetpw":true}]}],"User_Specs":[`+root+","+group+`]}`, machine())
	if err != nil || sudoKeeps(&sudoers{}, s) == nil || sudoKeeps(s, s) != nil {
		t.Errorf("%+v %v", s, err)
	}
	for _, raw := range []string{"", "syntax error", "{", `{"User_Specs":3}`} {
		if s, err := readSudoers(raw, machine()); err == nil {
			t.Errorf("%q gave %+v", raw, s)
		}
	}
	if s, err := readSudoers("{}", accounts.Reader{FS: fstest.MapFS{}}); err == nil {
		t.Errorf("without accounts: %+v", s)
	}
}
