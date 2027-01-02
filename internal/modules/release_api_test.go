package modules

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/modules/api"
	"github.com/nova-desktop/nova/internal/updater"
)

const released = "api/released"

// TestAPI07_T06_ComparedWithTheReleaseBefore stops a release that breaks the
// programs of today (API-07). Each release keeps its description in the
// project, and the next one is compared with it:
//
//	go run ./tools/release interface -version 1.2.0 -keep   before the tag
//	go run ./tools/release interface -version 1.2.0         at the tag
//
// Everything that Compare reports is a promise broken within a main version.
// The way out is to keep the old form and to announce its end, not to write
// the file again.
func TestAPI07_T06_ComparedWithTheReleaseBefore(t *testing.T) {
	k := coretest.New(t, Register)
	before, wrong, err := examine(released, os.Getenv("NOVA_KEEP_INTERFACE"), os.Getenv("NOVA_RELEASE"), api.Describe(k.Kernel))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range wrong {
		t.Error(s)
	}
	if before == "" {
		t.Log("there is no release yet that could be broken")
	}
}

// examine compares the present description with the one of the release before.
// keep is a version that stores it afterwards, release one that must have
// stored exactly this one. Both are empty in everyday tests.
func examine(dir, keep, release string, now *api.Document) (before string, wrong []string, err error) {
	v := cmp.Or(keep, release)
	if v != "" && !updater.ValidVersion(v) {
		return "", nil, fmt.Errorf("%q is not a version", v)
	}
	files, err := filepath.Glob(filepath.Join(dir, "*"+ending))
	if err != nil {
		return "", nil, err
	}
	for _, f := range files {
		x := strings.TrimSuffix(filepath.Base(f), ending)
		if v != "" && (updater.Compare(x, v) >= 0 || mainOf(x) != mainOf(v)) {
			continue // a new main version may break what the one before promised
		}
		if before == "" || updater.Compare(x, before) > 0 {
			before = x
		}
	}
	if before != "" {
		old, err := description(filepath.Join(dir, before+ending))
		if err != nil {
			return before, nil, err
		}
		if len(old.Paths) == 0 {
			return before, nil, fmt.Errorf("the description of %s says nothing", before)
		}
		for _, s := range api.Compare(old, now) {
			wrong = append(wrong, "since version "+before+": "+s)
		}
	}
	own := filepath.Join(dir, v+ending)
	switch {
	case len(wrong) > 0: // a broken promise does not become the new measure
	case keep != "":
		return before, nil, keepDescription(own, now)
	case release != "" && !strings.Contains(release, "-"): // early versions promise nothing
		kept, err := description(own)
		if errors.Is(err, fs.ErrNotExist) {
			return before, []string{"version " + release + " has not kept its description, so the next one could break it unseen. Run: go run ./tools/release interface -version " + release + " -keep"}, nil
		}
		if err != nil {
			return before, nil, err
		}
		for _, s := range append(api.Compare(kept, now), api.Compare(now, kept)...) {
			wrong = append(wrong, "the description kept for "+release+" is not the one of this version: "+s)
		}
	}
	return before, wrong, nil
}

const ending = ".json.gz"

func mainOf(version string) string { m, _, _ := strings.Cut(version, "."); return m }

func description(path string) (*api.Document, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	var d api.Document
	return &d, json.NewDecoder(z).Decode(&d)
}

func keepDescription(path string, d *api.Document) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	if err := errors.Join(json.NewEncoder(z).Encode(d), z.Close()); err != nil {
		return err
	}
	return os.WriteFile(path, b.Bytes(), 0o644)
}

// A description that went through a file says the same as before; otherwise the
// comparison would find differences that nobody made, or miss real ones.
func TestAPI07_KeptDescriptionSaysTheSame(t *testing.T) {
	k := coretest.New(t, Register)
	now := api.Describe(k.Kernel)
	path := filepath.Join(t.TempDir(), "x"+ending)
	if err := keepDescription(path, now); err != nil {
		t.Fatal(err)
	}
	old, err := description(path)
	if err != nil {
		t.Fatal(err)
	}
	if l := api.Compare(old, now); len(l) != 0 {
		t.Fatal(l)
	}
	lose(old, now)
	if l := api.Compare(old, now); len(l) != 1 {
		t.Fatalf("a lost function is not found: %v", l)
	}
}

// lose lets old have a function that is not in now.
func lose(old, now *api.Document) {
	for p := range now.Paths {
		if op, ok := now.Paths[p]["post"]; ok && op.Nova.State == "stable" {
			op.ID = "gone." + op.ID
			old.Paths["/api/v1/wish/gone"] = map[string]api.Operation{"post": op}
			return
		}
	}
}

// From one release to the next, as the release tool does it.
func TestAPI07_EveryReleaseKeepsItsDescription(t *testing.T) {
	k := coretest.New(t, Register)
	dir := filepath.Join(t.TempDir(), "released")
	more, now := api.Describe(k.Kernel), api.Describe(k.Kernel) // more has a function that is lost later
	lose(more, now)
	step := func(keep, release string, d *api.Document, before, wrong string) {
		t.Helper()
		b, w, err := examine(dir, keep, release, d)
		if err != nil || b != before || (wrong == "") != (len(w) == 0) || !strings.Contains(strings.Join(w, "\n"), wrong) {
			t.Fatalf("keep %q, release %q: before %q, %v, %v", keep, release, b, w, err)
		}
	}
	step("", "", now, "", "")
	step("", "1.0.0", now, "", "has not kept its description")
	step("", "1.0.0-beta.1", now, "", "")
	step("1.0.0", "", now, "", "")
	step("", "1.0.0", now, "", "")
	step("", "1.0.0", more, "", "is not the one of this version") // something was added after it was kept
	step("1.10.0", "", more, "1.0.0", "")
	step("", "1.10.0", more, "1.0.0", "")
	step("", "", now, "1.10.0", "is gone")
	step("1.11.0", "", now, "1.10.0", "is gone")
	step("", "1.11.0", now, "1.10.0", "is gone")
	step("1.9.1", "", now, "1.0.0", "") // a correction of an earlier version has its own measure
	step("2.0.0", "", now, "", "")
	step("", "2.0.0", now, "", "")
	if _, err := os.Stat(filepath.Join(dir, "1.11.0"+ending)); err == nil {
		t.Fatal("a broken promise became the new measure")
	}
	if _, _, err := examine(dir, "../x", "", now); err == nil {
		t.Fatal("a wrong number was accepted")
	}
}
