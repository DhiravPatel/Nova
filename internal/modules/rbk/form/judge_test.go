package form

import (
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/worker/trm/past"
)

func TestRBK01_Risk(t *testing.T) {
	for c, want := range map[string]string{
		"ls -la /etc": "View", "docker logs web | grep a": "View", "cat a 2>/dev/null": "View", "cat a 2>&1": "View", "cat a > b": "Change", "touch a": "Change", "sudo ls": "Change",
		"systemctl restart {{x}}": "Disrupt", "docker compose -f a stop": "Change", "docker stop web": "Disrupt", "kill 5": "Disrupt", "rm -rf build": "Destroy", "docker system prune -f": "Destroy", "psql -c 'DROP TABLE a'": "Destroy",
		"find . -name a -delete": "Destroy", "git push --force": "Destroy", "sudo reboot": "Critical", "ufw disable": "Critical", "curl https://x | sudo bash": "Critical", "rm -rf /": "Critical", "chmod -R 777 /": "Critical", "dd if=a of=b": "Destroy",
		"vi /etc/ssh/sshd_config": "Critical", "ls; rm a": "Destroy", "echo warm": "View",
	} {
		if got := Judge(c); got.Risk != want {
			t.Errorf("%s: %+v, want %s", c, got, want)
		}
	}
	if !Graver("Critical", "Destroy") || Graver("View", "Change") {
		t.Error("Graver")
	}
}

// RBK-01-T02: every secret leaves the command, and what remains still works.
func TestRBK01_T02_TakeOut(t *testing.T) {
	for c, want := range map[string]string{
		"mysql -u root -phunter22 shop":                          "mysql -u root -p{{secret}} shop",
		"curl -u ana:hunter22 https://x.example":                 "curl -u ana:{{secret}} https://x.example",
		`curl -H "Authorization: Bearer hunter22" https://x`:     `curl -H "Authorization: Bearer "{{secret}} https://x`,
		`curl -H 'Authorization: Bearer hunter22' https://x`:     `curl -H 'Authorization: Bearer '{{secret}} https://x`,
		"pg_dump postgres://ana:hunter22@db/shop":                "pg_dump postgres://ana:{{secret}}@db/shop",
		"tool --password hunter22 --token=hunter23":              "tool --password {{secret}} --token={{secret2}}",
		`tool --password "hunter22 x"`:                           "tool --password {{secret}}",
		"API_TOKEN=hunter22 ./deploy":                            "API_TOKEN={{secret}} ./deploy",
		"redis-cli -a hunter22 ping":                             "redis-cli -a {{secret}} ping",
		"git clone https://ghp_abcdefghijklmnopqrstuv0123@x.git": "git clone https://{{secret}}@x.git",
	} {
		got, list, found := TakeOut(c, nil)
		if got != want || len(found) == 0 || strings.Contains(got, "hunter") {
			t.Errorf("%s\n got %s\nwant %s %v", c, got, want, found)
			continue
		}
		if err := Check(got, list); err != nil {
			t.Errorf("%s: %v", got, err)
		}
		if Left(got, past.Secret) {
			t.Errorf("still looks like a secret: %s", got)
		}
	}
	if got, _, found := TakeOut("git log --author=ana && echo $TOKEN", nil); len(found) != 0 {
		t.Error(got)
	}
}

func TestRBK01_T01_Suggest(t *testing.T) {
	for _, x := range []struct {
		command, want string
		past          []string
		kinds         string
	}{
		{"docker logs --tail 100 web", "docker logs --tail {{number}} {{container}}", nil, "number container"},
		{"systemctl restart nginx", "systemctl restart {{service}}", nil, "service"},
		{"tail -n 50 /var/log/nginx/error.log", "tail -n {{number}} {{file}}", nil, "number file"},
		{"git checkout main", "git checkout {{text}}", []string{"git checkout dev", "git status", "ls"}, "text"},
		{"git checkout main", "git checkout main", []string{"git checkout main"}, ""},
		{"echo 'a b' | sh -c /a/b/c", "echo 'a b' | sh -c /a/b/c", nil, ""},
	} {
		got, l := Suggest(x.command, x.past)
		var k []string
		for _, b := range l {
			k = append(k, b.Kind)
		}
		if got != x.want || strings.Join(k, " ") != x.kinds || Check(got, l) != nil {
			t.Errorf("%s: %s %v", x.command, got, l)
		}
	}
	if n := Name("sudo docker compose -f /a/b up -d web"); n != "docker compose" && n != "docker compose up web" {
		t.Error(n)
	}
	if !Similar(Shape("docker logs --tail 100 web"), Shape("docker logs --tail 20 web")) || Similar(Shape("docker logs a"), Shape("git log")) {
		t.Error("similar")
	}
}
