package past

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func book(t testing.TB, root string, who string) *Book {
	b, err := Open(root, bytes.Repeat([]byte{7}, KeySize), who)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func all(t testing.TB, b *Book) (out []Entry) {
	if err := b.Each(func(e Entry) bool { out = append(out, e); return true }); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestTRM08_T07_OnlyForThePerson(t *testing.T) {
	root := t.TempDir()
	b := book(t, root, "ann")
	for i := range 20 {
		if err := b.Add(Entry{Command: fmt.Sprintf("make zebra%d", i), Folder: "/srv/zebra", At: int64(i)}); err != nil {
			t.Fatal(err)
		}
	}
	l := all(t, b)
	if len(l) != 20 || l[0].Command != "make zebra19" || l[19].Command != "make zebra0" {
		t.Fatalf("%+v", l)
	}
	_ = filepath.Walk(root, func(p string, st os.FileInfo, _ error) error {
		if st.Mode().Perm()&0o077 != 0 && p != root {
			t.Errorf("%s: %v", p, st.Mode())
		}
		if raw, _ := os.ReadFile(p); bytes.Contains(raw, []byte("zebra")) {
			t.Errorf("%s can be read", p)
		}
		return nil
	})
	// Somebody else with the same account, and somebody with another key.
	if l := all(t, book(t, root, "bob")); len(l) != 0 {
		t.Fatal("another person reads it")
	}
	o, _ := Open(root, bytes.Repeat([]byte{8}, KeySize), "ann")
	if l := all(t, o); len(l) != 0 {
		t.Fatal("another key opens it")
	}
}

func TestTRM08_T03_NothingSecret(t *testing.T) {
	for _, c := range []string{
		" ls", "\tls", "", "   ",
		"mysql -u root -phunter2 shop", "curl -u ann:hunter2 https://example.org", "export API_TOKEN=abc123", "PGPASSWORD=x psql",
		"sshpass -p hunter2 ssh a@b", "git clone https://ann:hunter2@example.org/x.git", "docker login -u ann -p hunter2", "echo hunter2 | sudo -S ls",
		"curl -H 'Authorization: Basic aGk6aG8=' http://x", "restic --password hunter2", "tool --db-password=hunter2", "redis-cli -a hunter2",
		"htpasswd -b users ann hunter2", "echo 'ann:hunter2' | chpasswd", "AWS_SECRET_ACCESS_KEY=wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY aws s3 ls", "ghp_0123456789abcdefghijABCDEFGHIJ012345", "a\xff",
	} {
		if Worth(c) {
			t.Errorf("kept: %q", c)
		}
	}
	for _, c := range []string{"ls -la", "git commit -m 'Explain the thing'", "make test", "docker compose up -d", "tar xzf a.tgz -C /tmp", "systemctl restart nginx", "ssh -p 22 ann@example.org", "grep -rn user: src"} {
		if !Worth(c) {
			t.Errorf("left out: %q", c)
		}
	}
}

func TestTRM08_RemoveClearTrimTorn(t *testing.T) {
	b := book(t, t.TempDir(), "ann")
	for i := range 50 {
		_ = b.Add(Entry{Command: fmt.Sprint("c", i)})
	}
	l := all(t, b)
	if n, err := b.Remove([]string{l[3].ID, l[10].ID, "nothing"}); n != 2 || err != nil {
		t.Fatal(n, err)
	}
	if got := all(t, b); len(got) != 48 || got[3].ID == l[3].ID {
		t.Fatal(len(got))
	}
	if n, err := b.Trim(10); n != 10 || err != nil {
		t.Fatal(n, err)
	}
	if got := all(t, b); len(got) != 10 || got[0].Command != "c49" {
		t.Fatal(got)
	}
	f, _ := b.files()
	w, _ := os.OpenFile(filepath.Join(b.dir, f[0]), os.O_APPEND|os.O_WRONLY, 0)
	_, _ = w.Write([]byte{0, 0, 1, 0, 9})
	w.Close()
	if got := all(t, b); len(got) != 10 {
		t.Fatal("a torn end hides the rest")
	}
	if b.Clear() != nil || len(all(t, b)) != 0 {
		t.Fatal("still there")
	}
}

func TestTRM08_ManyShellsAtOnce(t *testing.T) {
	root := t.TempDir()
	var wg sync.WaitGroup
	for s := range 8 {
		wg.Go(func() {
			b := book(t, root, "ann")
			for i := range 100 {
				if err := b.Add(Entry{Command: fmt.Sprintf("s%d-%d", s, i)}); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	if n := len(all(t, book(t, root, "ann"))); n != 800 {
		t.Fatal(n)
	}
}

func TestTRM08_T07_SearchAll(t *testing.T) {
	if testing.Short() {
		t.Skip()
	}
	b := book(t, t.TempDir(), "ann")
	if err := os.MkdirAll(b.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	n := 0
	for i := range Most {
		r, _ := b.seal(Entry{Command: fmt.Sprintf("docker compose -f production.yaml logs web-%d --follow", i), Folder: "/home/ann/shop", At: int64(i)})
		buf.Write(r)
		if buf.Len() > piece {
			n++
			_ = os.WriteFile(filepath.Join(b.dir, fmt.Sprintf("past-%08d", n)), buf.Bytes(), 0o600)
			buf.Reset()
		}
	}
	at := time.Now()
	hits := 0
	_ = b.Each(func(e Entry) bool {
		if strings.Contains(e.Command, "nowhere") {
			hits++
		}
		return true
	})
	t.Logf("200,000 entries without a hit: %v", time.Since(at))
	if d := time.Since(at); d > 3*time.Second {
		t.Fatal(d)
	}
}
