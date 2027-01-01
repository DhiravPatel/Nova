package dep

import (
	"context"
	"errors"
	"io/fs"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/worker/run/rt"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

const stepsMax = 2000

// found is one step of a database in the files of a release.
type found struct {
	name string
	file safefs.Name
}

// Steps compares the database steps of a stored release with those of the
// former one, by their names. Nothing is run and no database is asked.
func (m *Module) Steps(ctx context.Context, in release.StepsIn) (release.Changes, error) {
	out := release.Changes{New: []release.Change{}, Gone: []release.Change{}}
	if id(in.App) != nil || id(in.Release) != nil || in.Former != "" && id(in.Former) != nil {
		return out, fault.NotFound()
	}
	if err := in.Plan.Check(); err != nil {
		return out, err
	}
	if in.Plan.Style != release.Folder {
		return out, nil // the files of an image are not here
	}
	d, err := m.app(in.App, false)
	if errors.Is(err, fs.ErrNotExist) {
		return out, gone()
	}
	if err != nil {
		return out, err
	}
	defer d.Close()
	now, err := d.Sub(safefs.Name(in.Release), false)
	if err != nil {
		return out, gone()
	}
	defer now.Close()
	tool, mine, err := listSteps(ctx, now)
	if err != nil {
		return out, words(err, "")
	}
	out.Tool = tool
	old := map[string]bool{}
	if in.Former != "" {
		// A former one that was removed meanwhile is not known: then all are new.
		if was, err := d.Sub(safefs.Name(in.Former), false); err == nil {
			defer was.Close()
			_, theirs, err := listSteps(ctx, was)
			if err != nil {
				return out, words(err, "")
			}
			here := map[string]bool{}
			for _, x := range mine {
				here[x.name] = true
			}
			for _, x := range theirs {
				old[x.name] = true
				if !here[x.name] {
					out.Gone = append(out.Gone, readStep(was, x))
				}
			}
		}
	}
	for _, x := range mine {
		if !old[x.name] {
			out.New = append(out.New, readStep(now, x))
		}
	}
	return out, nil
}

var (
	djangoFile  = regexp.MustCompile(`^\d{4}_\w+\.py$`)
	alembicFile = regexp.MustCompile(`(?m)^down_revision\b`)
	numbered    = regexp.MustCompile(`^(?:[VU]?\d+[._-]|\d{8,})`)
)

// listSteps finds the steps of the tools that are known. The tool with the
// clearest sign decides; its steps come in the order of their names.
func listSteps(ctx context.Context, top *safefs.Dir) (tool string, all []found, err error) {
	by := map[string][]found{}
	has := map[string]bool{}
	journal := map[string]bool{}
	add := func(t, name string, f safefs.Name) {
		if len(by[t]) < stepsMax {
			by[t] = append(by[t], found{name, f})
		}
	}
	err = walk(ctx, top, func(d *safefs.Dir, n, rel safefs.Name, st safefs.Info) (bool, error) {
		base, dir := string(n), path.Dir(string(rel))
		if st.Kind == safefs.Folder {
			return base != "node_modules" && base != "site-packages" && base != seeds && !n.Hidden() && strings.Count(string(rel), "/") < 8, nil
		}
		if st.Kind != safefs.File {
			return false, nil
		}
		folder := path.Base(dir)
		switch ext := path.Ext(base); {
		case base == "manage.py" || base == "alembic.ini" || strings.HasPrefix(base, "knexfile."):
			has[base[:strings.IndexByte(base, '.')]] = true
		case base == "migration.sql" && strings.Contains(dir, "/"):
			// prisma/migrations/<step>/migration.sql, also in other folders
			add("prisma", folder, rel)
		case base == "_journal.json" && folder == "meta":
			journal[path.Dir(dir)] = true
		case djangoFile.MatchString(base) && folder == "migrations":
			add("django", strings.TrimPrefix(path.Dir(dir)+"/", "./")+strings.TrimSuffix(base, ext), rel)
		case ext == ".py" && folder == "versions":
			if b, err := rt.ReadFile(d, n, 1<<20); err == nil && alembicFile.Match(b) {
				add("alembic", strings.TrimSuffix(base, ext), rel)
			}
		case ext == ".rb" && strings.HasSuffix("/"+dir, "/db/migrate"):
			add("rails", strings.TrimSuffix(base, ext), rel)
		case (ext == ".js" || ext == ".ts" || ext == ".cjs" || ext == ".mjs") && folder == "migrations" && numbered.MatchString(base) && !strings.HasSuffix(base, ".d.ts"):
			add("knex", strings.TrimSuffix(base, ext), rel)
		case ext == ".sql" && !strings.HasSuffix(base, ".down.sql") && !strings.HasPrefix(base, "U") && (folder == "migrations" || folder == "migration" || folder == "migrate" || folder == "drizzle" || numbered.MatchString(base)):
			add("sql "+dir, strings.TrimSuffix(strings.TrimSuffix(base, ext), ".up"), rel)
		}
		return false, nil
	})
	if err != nil {
		return "", nil, err
	}
	var plain []found
	for _, k := range slices.Sorted(keys(by)) {
		dir, ok := strings.CutPrefix(k, "sql ")
		if !ok {
			continue
		}
		if journal[dir] {
			by["drizzle"] = append(by["drizzle"], by[k]...)
		} else if f := path.Base(dir); f != "." && (strings.HasPrefix(f, "migrat") || f == "versions" || f == "drizzle") {
			plain = append(plain, by[k]...)
		}
	}
	by["sql"] = plain
	if !has["manage"] {
		delete(by, "django")
	}
	if !has["alembic"] && len(by["django"]) > 0 {
		delete(by, "alembic")
	}
	for _, t := range []string{"prisma", "drizzle", "django", "alembic", "rails", "knex", "sql"} {
		if l := by[t]; len(l) > 0 {
			slices.SortStableFunc(l, func(a, b found) int { return strings.Compare(a.name, b.name) })
			return t, l, nil
		}
	}
	return "", nil, nil
}

func keys[V any](m map[string]V) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// Marks behind which a file says how to take the step back.
var (
	sqlDown  = regexp.MustCompile(`(?mi)^\s*--\s*(?:\+goose down|migrate:down|\+migrate down|down migration|rollback)\b`)
	codeDown = regexp.MustCompile(`(?m)^(?:exports\.down\b|module\.exports\.down\b|export (?:async )?(?:function|const) down\b|def downgrade\b|\s+(?:async )?down\s*[(:=]|\s*def down\b)`)
)

func readStep(d *safefs.Dir, f found) release.Change {
	c := release.Change{Name: safefs.Name(f.name).Display(), File: f.file.Display(), Dangers: []string{}, Unread: true}
	p, n, err := at(d, f.file, false)
	if err != nil {
		return c
	}
	defer p.Close()
	b, err := rt.ReadFile(p, n, 2<<20)
	if err != nil {
		return c
	}
	text := string(b)
	if filepath.Ext(string(f.file)) == ".sql" {
		if i := sqlDown.FindStringIndex(text); i != nil {
			text = text[:i[0]]
		}
		c.Dangers, c.What, c.Unread = readSQL(text)
		c.What = safefs.Name(c.What).Display()
		return c
	}
	// A program can do anything, so it stays "not read". What it says in the
	// usual words is still worth a warning.
	if i := codeDown.FindStringIndex(text); i != nil {
		text = text[:i[0]]
	}
	for _, w := range usualWords {
		if m := w.rule.FindStringSubmatch(text); m != nil {
			c.Dangers = append(c.Dangers, w.danger)
			if c.What == "" {
				c.What = safefs.Name(m[1]).Display()
			}
		}
	}
	return c
}

var usualWords = func() []struct {
	danger string
	rule   *regexp.Regexp
} {
	arg := `\s*\(?\s*(?:model_name\s*=\s*|name\s*=\s*)?["'` + "`" + `:]?([A-Za-z0-9_.]*)`
	mk := func(d, r string) struct {
		danger string
		rule   *regexp.Regexp
	} {
		return struct {
			danger string
			rule   *regexp.Regexp
		}{d, regexp.MustCompile(r + arg)}
	}
	return []struct {
		danger string
		rule   *regexp.Regexp
	}{
		mk("drop-column", `\b(?:migrations\.RemoveField|op\.drop_column|batch_op\.drop_column|dropColumns?|remove_columns?|removeColumn)`),
		mk("drop-table", `\b(?:migrations\.DeleteModel|op\.drop_table|dropTable(?:IfExists)?|drop_table)`),
		mk("rename", `\b(?:migrations\.Rename(?:Field|Model)|op\.rename_table|renameColumn|renameTable|rename_column|rename_table)`),
		mk("type", `\b(?:migrations\.AlterField|op\.alter_column|batch_op\.alter_column|change_column|changeColumn)`),
	}
}()
