package unit

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A value reaches the program and nothing else.
func TestSCR02_Hand(t *testing.T) {
	for _, plain := range []bool{true, false} {
		t.Run(map[bool]string{true: "input", false: "memory"}[plain], func(t *testing.T) {
			u := units(t, plain)
			if plain {
				u.Memory = t.TempDir()
			} else if u.memory() == "" {
				t.Skip("this account has no storage in memory")
			}
			ctx := context.Background()
			s := sh("hand-one", `echo "is $PAY_KEY"; echo "file $(cat "$CERT")"; test ${#PAY_KEY} = 19 && echo fits; echo "$CERT"; exec sleep 30`)
			s.Hand = &Hand{Env: map[string]string{"PAY_KEY": "plain-looking words"}, Files: map[string]string{"CERT": "line1\nline2-of-it"}, Hide: []string{"plain-looking words", "line2-of-it"}}
			if _, err := u.Start(ctx, s); err != nil {
				t.Fatal(err)
			}
			until(t, "the output", func() bool { return strings.Contains(texts(t, u, s.ID), "secrets/hand-one/CERT") })
			out := texts(t, u, s.ID)
			if !strings.Contains(out, "fits") || strings.Contains(out, "plain-looking") || strings.Contains(out, "line2-of-it") {
				t.Errorf("%s", out)
			}
			file := filepath.Join(u.memory(), "nova", "secrets", s.ID, "CERT")
			if st, err := os.Stat(file); err != nil || st.Mode().Perm() != 0o400 {
				t.Errorf("%v %v", st, err)
			}
			if l, _ := os.ReadDir(filepath.Join(u.memory(), "nova", "hand")); len(l) > 0 {
				t.Error("the values still lie where they were handed over")
			}
			_ = filepath.WalkDir(u.Root, func(p string, d os.DirEntry, _ error) error {
				if b, _ := os.ReadFile(p); strings.Contains(string(b), "plain-looking") {
					t.Errorf("%s holds the value", p)
				}
				return nil
			})
			if _, err := u.Stop(ctx, s.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(file); err == nil {
				t.Error("the file in memory stayed")
			}
		})
	}
}

func TestSCR02_HandRestartsAndRefusals(t *testing.T) {
	u := units(t, true)
	u.Memory = t.TempDir()
	ctx := context.Background()
	s := sh("hand-two", `echo "has $A"; exit 3`)
	s.Hand = &Hand{Env: map[string]string{"A": "short1"}}
	if _, err := u.Start(ctx, s); err != nil {
		t.Fatal(err)
	}
	if st, err := u.Wait(ctx, s.ID, nil); err != nil || st.Reason != ByCrash || strings.Count(texts(t, u, s.ID), "has short1") != 3 {
		t.Errorf("%+v %v %s", st, err, texts(t, u, s.ID))
	}
	s.Hand = &Hand{Env: map[string]string{"A B": "x"}}
	if _, err := u.Start(ctx, s); err == nil {
		t.Error("a wrong name was accepted")
	}
	// A keeper that finds nothing does not start the program.
	d, _ := u.Dir(s.ID)
	s.Hand, s.Handed = nil, true
	if err := writeJSON(filepath.Join(d, "spec.json"), s); err != nil {
		t.Fatal(err)
	}
	t.Setenv(handVar, "")
	if err := Run(ctx, d); err != nil {
		t.Fatal(err)
	}
	if st := u.State(s.ID); st.Reason != ByStart || strings.Contains(texts(t, u, s.ID), "has  ") {
		t.Errorf("%+v", st)
	}
}

func TestEnvEntries(t *testing.T) {
	list, wrong := EnvEntries("# remark\r\nexport A = 1 # one\nKEY=\"-----BEGIN\nabc=\n-----END\" # end\nB='x #y'\nnothing\nC=${A}\nD=\"open\nE=a\\n\"b\n")
	want := []EnvEntry{{"A", "1", 2}, {"KEY", "-----BEGIN\nabc=\n-----END", 3}, {"B", "x #y", 6}, {"C", "${A}", 8}, {"D", "\"open", 9}, {"E", "a\\n\"b", 10}}
	if !slices.Equal(list, want) || !slices.Equal(wrong, []int{7, 9}) {
		t.Errorf("%+v %v", list, wrong)
	}
}
