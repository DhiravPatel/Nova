package dbs

import (
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Step files of a project: many projects describe each change of their
// structure in a file, so that all environments become equal (DBS-11).
const (
	OpStepsLook  = "databases.steps.look"
	OpStepsWrite = "databases.steps.write"
)

type StepsIn struct {
	Dir safefs.Name `json:"dir"`
}

type StepsLook struct {
	Tool   string `json:"tool"`   // empty: none was found
	Folder string `json:"folder"` // inside the project
	// Writes: NOVA knows the form of its files. Others are written in a
	// programming language, and a person has to do it.
	Writes bool   `json:"writes"`
	Last   string `json:"last,omitempty"` // the newest file
}

type StepsWrite struct {
	Dir  safefs.Name `json:"dir"`
	Name string      `json:"name"`
	Up   string      `json:"up"`
	Down string      `json:"down"`
}

type StepsWritten struct {
	Path string `json:"path"`
}

// RegisterSteps adds the operations for step files.
func RegisterSteps(r *ops.Registry) {
	ops.Handle(r, OpStepsLook, func(_ *ops.Call, in StepsIn) (StepsLook, error) { return stepsLook(in.Dir) })
	ops.Handle(r, OpStepsWrite, stepsWrite)
}

var stepTools = []struct {
	folder, tool string
	mark         string // a file of the project that proves the tool
	file         *regexp.Regexp
	writes       bool
}{
	{"prisma/migrations", "prisma", "prisma/schema.prisma", regexp.MustCompile(`^\d{14}_`), true},
	{"supabase/migrations", "supabase", "", regexp.MustCompile(`^\d{14}_.*\.sql$`), true},
	{"db/migrations", "dbmate", "", regexp.MustCompile(`^\d{14}_.*\.sql$`), true},
	{"database/migrations", "laravel", "artisan", regexp.MustCompile(`\.php$`), false},
	{"db/migrate", "rails", "", regexp.MustCompile(`\.rb$`), false},
	{"alembic/versions", "alembic", "", regexp.MustCompile(`\.py$`), false},
	{"drizzle", "drizzle", "", regexp.MustCompile(`^\d{4}_.*\.sql$`), false},
	{"migrations", "migrate", "", regexp.MustCompile(`^\d+_.*\.up\.sql$`), true},
	{"src/main/resources/db/migration", "flyway", "", regexp.MustCompile(`^V\d+(_\d+)*__.*\.sql$`), true},
	{"sql", "flyway", "", regexp.MustCompile(`^V\d+(_\d+)*__.*\.sql$`), true},
}

const filesMax = 20_000

// folderIn opens a folder below the project without following links out of it.
func folderIn(root *safefs.Dir, rel string) (*safefs.Dir, error) {
	return root.Walk(safefs.Name(rel), nil)
}

func stepsLook(dir safefs.Name) (out StepsLook, err error) {
	root, err := safefs.Open(dir)
	if err != nil {
		return out, safefs.Fault(err, dir)
	}
	defer root.Close()
	for _, t := range stepTools {
		if t.mark != "" {
			d, n, err := markIn(root, t.mark)
			if err != nil {
				continue
			}
			_, err = d.Lstat(n)
			d.Close()
			if err != nil {
				continue
			}
		}
		d, err := folderIn(root, t.folder)
		if err != nil {
			continue
		}
		last, n := "", 0
		err = d.Each(func(e safefs.Entry) error {
			if n++; n > filesMax {
				return fs.SkipAll
			}
			if t.file.MatchString(string(e.Name)) && string(e.Name) > last {
				last = string(e.Name)
			}
			return nil
		})
		d.Close()
		if err != nil && !errors.Is(err, fs.SkipAll) || last == "" {
			continue
		}
		return StepsLook{Tool: t.tool, Folder: t.folder, Writes: t.writes, Last: last}, nil
	}
	return out, nil
}

func markIn(root *safefs.Dir, mark string) (*safefs.Dir, safefs.Name, error) {
	folder, name, ok := strings.Cut(mark, "/")
	if !ok {
		d, err := root.Reopen()
		return d, safefs.Name(mark), err
	}
	d, err := folderIn(root, folder)
	return d, safefs.Name(name), err
}

var unfit = regexp.MustCompile(`[^a-z0-9]+`)

func stepsWrite(_ *ops.Call, in StepsWrite) (out StepsWritten, err error) {
	if len(in.Up) == 0 || len(in.Up)+len(in.Down) > 1<<20 {
		return out, fault.Invalid("edits", "These changes do not fit into a step file.")
	}
	l, err := stepsLook(in.Dir)
	if err != nil {
		return out, err
	}
	if l.Tool == "" || !l.Writes {
		return out, fault.New(409, "DBS-STEP-FILES", "NOVA cannot write step files for this project.", "Copy the statements and write the step with the project's own tool.")
	}
	name := strings.Trim(unfit.ReplaceAllString(strings.ToLower(in.Name), "_"), "_")
	if name = name[:min(len(name), 60)]; name == "" {
		name = "change"
	}
	root, err := safefs.Open(in.Dir)
	if err != nil {
		return out, safefs.Fault(err, in.Dir)
	}
	defer root.Close()
	d, err := folderIn(root, l.Folder)
	if err != nil {
		return out, safefs.Fault(err, safefs.Name(l.Folder))
	}
	defer d.Close()
	stamp := time.Now().UTC().Format("20060102150405")
	put := func(d *safefs.Dir, n, text string) error {
		if _, err := d.NewFile(safefs.Name(n), []byte(text)); err != nil {
			return safefs.Fault(err, safefs.Name(n))
		}
		return nil
	}
	file := ""
	switch l.Tool {
	case "prisma":
		file = stamp + "_" + name
		if err := d.NewFolder(safefs.Name(file)); err != nil {
			return out, safefs.Fault(err, safefs.Name(file))
		}
		sub, err := d.Sub(safefs.Name(file), true)
		if err != nil {
			return out, safefs.Fault(err, safefs.Name(file))
		}
		defer sub.Close()
		file += "/migration.sql"
		err = put(sub, "migration.sql", in.Up)
		if err != nil {
			return out, err
		}
	case "dbmate":
		file = stamp + "_" + name + ".sql"
		if err := put(d, file, "-- migrate:up\n"+in.Up+"\n-- migrate:down\n"+in.Down); err != nil {
			return out, err
		}
	case "migrate":
		digits := l.Last[:strings.IndexByte(l.Last, '_')]
		if len(digits) < 12 { // counted, not by date
			var n int
			if _, err := fmt.Sscanf(digits, "%d", &n); err != nil {
				return out, err
			}
			stamp = fmt.Sprintf("%0*d", len(digits), n+1)
		}
		file = stamp + "_" + name + ".up.sql"
		if err := put(d, file, in.Up); err != nil {
			return out, err
		}
		if err := put(d, stamp+"_"+name+".down.sql", in.Down); err != nil {
			return out, err
		}
	case "flyway":
		n := 0
		if err := d.Each(func(e safefs.Entry) error {
			var v int
			if _, err := fmt.Sscanf(string(e.Name), "V%d", &v); err == nil {
				n = max(n, v)
			}
			return nil
		}); err != nil {
			return out, safefs.Fault(err, safefs.Name(l.Folder))
		}
		file = fmt.Sprintf("V%d__%s.sql", n+1, name)
		if err := put(d, file, in.Up); err != nil {
			return out, err
		}
	default:
		file = stamp + "_" + name + ".sql"
		if err := put(d, file, in.Up); err != nil {
			return out, err
		}
	}
	return StepsWritten{l.Folder + "/" + file}, nil
}
