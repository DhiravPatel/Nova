package copies

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"time"

	"github.com/nova-desktop/nova/internal/paths"
)

// Present describes the records that are in use now.
type Present struct {
	Problem string `json:"problem,omitempty"`
	LastAt  string `json:"lastAt,omitempty"`
	Later   int    `json:"later"` // audit entries that the copy does not have
}

// Look reads the present records without changing them, sound or not.
func Look(ctx context.Context, d paths.Dirs, since string) (p Present) {
	db, err := sql.Open("sqlite", "file:"+(&url.URL{Path: d.Records()}).EscapedPath()+"?mode=ro&_pragma=query_only(ON)&_pragma=busy_timeout(3000)")
	if err == nil {
		defer db.Close()
		var last sql.NullString
		if err = db.QueryRowContext(ctx, `SELECT max(at), count(CASE WHEN at > ? THEN 1 END) FROM audit`, since).Scan(&last, &p.Later); err == nil {
			p.LastAt = last.String
			var r string
			if err = db.QueryRowContext(ctx, `PRAGMA quick_check(1)`).Scan(&r); err == nil && r != "ok" {
				err = errors.New(r)
			}
		}
	}
	if err != nil {
		p.Problem = err.Error()
	}
	return p
}

// Work carries out one step for the console with the rights of Core, in a
// process of its own: `nova records-work <step> …`. The answer is JSON.
//
//	list | check NAME | look TIME | prepare NOTE (the content on in, if NOTE.copy is "file") | place
func Work(ctx context.Context, d paths.Dirs, args []string, in io.Reader, out io.Writer, try func(context.Context, string) error) error {
	step, rest := "", ""
	if len(args) > 0 {
		step = args[0]
	}
	if len(args) > 1 {
		rest = args[1]
	}
	var v any
	var err error
	switch step {
	case "list":
		v, err = List(d)
	case "check":
		if !fileName.MatchString(rest) {
			return fmt.Errorf("%q is not the name of a copy", rest)
		}
		v, _ = Check(ctx, d, filepath.Join(Dir(d), rest))
	case "look":
		v = Look(ctx, d, rest)
	case "prepare":
		var n Restored
		if err := json.Unmarshal([]byte(rest), &n); err != nil {
			return err
		}
		if n.Copy != FromFile {
			in = nil
		}
		v, err = Prepare(ctx, d, n, in, try)
	case "place":
		v, err = Place(d, time.Now())
	default:
		return errors.New("unknown step")
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(v)
}

// FromFile is the name of a copy that arrives from outside of the folder.
const FromFile = "file"
