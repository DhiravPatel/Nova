package svc

import "testing"

func TestSVC02_T02_LineOfTheMistake(t *testing.T) {
	for _, c := range []struct{ name, out, want, file string }{
		{"nginx", "nginx: [emerg] unknown directive \"foo\" in /etc/nginx/sites-enabled/shop:14\nnginx: configuration file /etc/nginx/nginx.conf test failed\n", "nginx would not start again: line 14 contains an error.", "/etc/nginx/sites-enabled/shop"},
		{"SSH", "/etc/ssh/sshd_config: line 7: Bad configuration option: Nonsense\n/etc/ssh/sshd_config: terminating, 1 bad configuration options\n", "SSH would not start again: line 7 contains an error.", "/etc/ssh/sshd_config"},
		{"Apache", "AH00526: Syntax error on line 3 of /etc/apache2/sites-enabled/a.conf:\nInvalid command\n", "Apache would not start again: line 3 contains an error.", "/etc/apache2/sites-enabled/a.conf"},
		{"HAProxy", "[ALERT] (1) : config : parsing [/etc/haproxy/haproxy.cfg:14] : unknown keyword\n", "HAProxy would not start again: line 14 contains an error.", "/etc/haproxy/haproxy.cfg"},
		{"Caddy", "Error: something else\n", "Caddy would not start again: its settings contain an error.", ""},
	} {
		f := mistake(c.name, c.out)
		if f.Message != c.want || f.Code != "SVC-02-E1" {
			t.Errorf("%s: %+v", c.name, f)
		}
		if got, _ := f.Data["file"].(string); got != c.file {
			t.Errorf("%s: file %q", c.name, got)
		}
	}
}
