package core

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite" // records
)

// Store is one database file with one writer and several readers.
type Store struct {
	r, w *sql.DB
	path string
}

func OpenStore(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	// Create the file with narrow rights before the database touches it.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	f.Close()
	dsn := func(extra string) string {
		return "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)" +
			"&_pragma=foreign_keys(ON)&_pragma=trusted_schema(OFF)&_pragma=cache_size(-2000)" + extra
	}
	w, err := sql.Open("sqlite", dsn("&_txlock=immediate"))
	if err != nil {
		return nil, err
	}
	w.SetMaxOpenConns(1)
	if err := w.Ping(); err != nil {
		w.Close()
		return nil, fmt.Errorf("records %s cannot be opened: %w (a copy comes back with: sudo nova records restore)", path, err)
	}
	r, err := sql.Open("sqlite", dsn("&_pragma=query_only(ON)"))
	if err != nil {
		w.Close()
		return nil, err
	}
	r.SetMaxOpenConns(4)
	r.SetMaxIdleConns(2)
	return &Store{r: r, w: w, path: path}, nil
}

// OpenSpare is OpenStore for what NOVA can do without or make again: a damaged
// file is set aside and a new one begun.
func OpenSpare(path string, log *slog.Logger) (*Store, error) {
	s, err := OpenStore(path)
	if err == nil {
		return s, nil
	}
	log.Error("a file cannot be opened, starting with a new one", "file", filepath.Base(path), "err", err)
	_ = os.Rename(path, path+".damaged")
	for _, x := range []string{"-wal", "-shm"} { // they would be read into the new file
		_ = os.Remove(path + x)
	}
	return OpenStore(path)
}

func (s *Store) Path() string { return s.path }
func (s *Store) Close() error { return joinErr(s.r.Close(), s.w.Close()) }

func joinErr(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

// Read is the pool for reading.
func (s *Store) Read() *sql.DB { return s.r }

func (s *Store) Tx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.w.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) Exec(ctx context.Context, q string, args ...any) (sql.Result, error) {
	return s.w.ExecContext(ctx, q, args...)
}

// Small gives back memory that only makes reading faster (SET-08), or takes it
// again.
func (s *Store) Small(ctx context.Context, on bool) error {
	size, idle, life := "-2000", 2, time.Duration(0)
	if on {
		size, idle, life = "-256", 1, 30*time.Second
	}
	s.r.SetMaxIdleConns(idle)
	s.r.SetConnMaxIdleTime(life)
	_, err := s.w.ExecContext(ctx, "PRAGMA cache_size="+size+"; PRAGMA shrink_memory")
	return err
}

// OpenCopy opens a copy only for reading and leaves no trace beside it. The
// file must not be in use by anybody.
func OpenCopy(path string) (*Store, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	r, err := sql.Open("sqlite", "file:"+(&url.URL{Path: path}).EscapedPath()+"?mode=ro&immutable=1&_pragma=query_only(ON)&_pragma=trusted_schema(OFF)&_pragma=cache_size(-2000)")
	if err != nil {
		return nil, err
	}
	r.SetMaxOpenConns(2)
	return &Store{r: r, w: r, path: path}, nil
}

// Check asks the database whether the file is sound.
func (s *Store) Check(ctx context.Context) error {
	var r string
	if err := s.r.QueryRowContext(ctx, "PRAGMA quick_check(1)").Scan(&r); err != nil {
		return err
	}
	if r != "ok" {
		return fmt.Errorf("records damaged: %s", r)
	}
	return nil
}

// Copy writes a complete copy while the file is in use.
func (s *Store) Copy(ctx context.Context, to string) error {
	if strings.ContainsRune(to, 0) {
		return fmt.Errorf("invalid path")
	}
	// The pool for reading refuses this statement, although it only reads here.
	_, err := s.w.ExecContext(ctx, "VACUUM INTO ?", to)
	if err == nil {
		err = os.Chmod(to, 0o600)
	}
	return err
}

// Migrate applies the steps of a module that are not applied yet. Steps are
// only ever added at the end of the list.
func (s *Store) Migrate(ctx context.Context, module string, steps []string) error {
	return s.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS migrations (module TEXT NOT NULL, step INTEGER NOT NULL, at TEXT NOT NULL, PRIMARY KEY (module, step)) STRICT`); err != nil {
			return err
		}
		var have int
		if err := tx.QueryRow(`SELECT count(*) FROM migrations WHERE module = ?`, module).Scan(&have); err != nil {
			return err
		}
		if have > len(steps) {
			return fmt.Errorf("the records of %s come from a newer version of NOVA (%d steps, this version knows %d)", module, have, len(steps))
		}
		for i := have; i < len(steps); i++ {
			if _, err := tx.Exec(steps[i]); err != nil {
				return fmt.Errorf("records of %s, step %d: %w", module, i+1, err)
			}
			if _, err := tx.Exec(`INSERT INTO migrations VALUES (?,?,?)`, module, i+1, Now()); err != nil {
				return err
			}
		}
		return nil
	})
}

// TimeFormat sorts as text.
const TimeFormat = "2006-01-02T15:04:05.000Z"

func FormatTime(t time.Time) string { return t.UTC().Format(TimeFormat) }
func Now() string                   { return FormatTime(time.Now()) }

// ParseTime also reads the times of the other parts, which have no
// milliseconds. What is no time is the zero time.
func ParseTime(s string) time.Time { t, _ := time.Parse(time.RFC3339, s); return t.UTC() }
