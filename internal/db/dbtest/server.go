package dbtest

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	my "github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/nova-desktop/nova/internal/db"
)

const (
	user      = "nova"
	startTime = 40 * time.Second
	// Stranger is an account that a rule of PostgreSQL refuses, with the
	// password of the main account.
	Stranger = "stranger"
)

// server is one private server for the whole test binary.
type server struct {
	kind    string
	env     string // names the program
	program string
	folders []string
	prepare func(s *server) (args []string, stop string, err error)
	exec    func(ctx context.Context, s *server, statement string) error // over a connection of its own

	once     sync.Once
	missing  string
	err      error
	bin      string // folder of the programs
	dir      string
	port     int
	password string
	mu       sync.Mutex
	n        int
	hold     io.WriteCloser // the guard ends the server when this closes
}

// guard starts the program and waits for the end of its own input, which
// comes by itself if the test binary is killed. Then the server and its folder
// go. $1 is the signal, $2 the folder.
const guard = `s=$1; d=$2; shift 2
"$@" >"$d/log" 2>&1 & p=$!
echo $p
read -r x
kill -"$s" $p 2>/dev/null
wait $p
rm -rf "$d"`

func (s *server) find() string {
	if p := os.Getenv(s.env); p != "" {
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			p = filepath.Join(p, s.program)
		}
		return p
	}
	for _, f := range s.folders {
		l, _ := filepath.Glob(f)
		slices.Sort(l)
		slices.Reverse(l) // the newest first
		for _, p := range l {
			if st, err := os.Stat(p); err == nil && st.Mode()&0o111 != 0 {
				return p
			}
		}
	}
	return ""
}

func (s *server) start() {
	p := s.find()
	if p == "" {
		s.missing = "no " + s.program + " on this computer; " + s.env + " names one"
		return
	}
	if os.Getuid() == 0 {
		s.missing = "database servers do not run as root"
		return
	}
	s.program, s.bin = p, filepath.Dir(p)
	var err error
	if s.dir, err = os.MkdirTemp("/tmp", "nvdb-"); err != nil {
		s.err = err
		return
	}
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	s.password = "pw-" + hex.EncodeToString(b)
	if s.err = s.launch(); s.err != nil {
		log, _ := os.ReadFile(filepath.Join(s.dir, "log"))
		if len(log) > 4000 {
			log = log[len(log)-4000:]
		}
		s.err = fmt.Errorf("%s does not start: %w\n%s", s.program, s.err, log)
		if s.hold != nil {
			s.hold.Close()
		}
		os.RemoveAll(s.dir)
	}
}

func (s *server) launch() error {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	s.port = l.Addr().(*net.TCPAddr).Port
	l.Close()
	if err := certificates(s.dir); err != nil {
		return err
	}
	args, signal, err := s.prepare(s)
	if err != nil {
		return err
	}
	c := exec.Command("/bin/sh", append([]string{"-c", guard, "guard", signal, s.dir, s.program}, args...)...)
	c.Env, c.Dir = environment(), s.dir
	if s.hold, err = c.StdinPipe(); err != nil {
		return err
	}
	if err := c.Start(); err != nil {
		return err
	}
	for end := time.Now().Add(startTime); ; time.Sleep(50 * time.Millisecond) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		err := s.exec(ctx, s, "SELECT 1")
		cancel()
		if err == nil || time.Now().After(end) {
			return err
		}
	}
}

// environment keeps settings of the person away from the programs.
func environment() []string {
	return []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LC_ALL=C", "TZ=UTC"}
}

func (s *server) run(program string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), startTime)
	defer cancel()
	c := exec.CommandContext(ctx, program, args...)
	c.Env, c.Dir = environment(), s.dir
	if out, err := c.CombinedOutput(); err != nil {
		return fmt.Errorf("%s: %w\n%s", filepath.Base(program), err, out)
	}
	return nil
}

func (s *server) file(name, content string) (string, error) {
	p := filepath.Join(s.dir, name)
	return p, os.WriteFile(p, []byte(content), 0o600)
}

func (s *server) database(t testing.TB) db.Address {
	t.Helper()
	if testing.Short() {
		t.Skip("needs a database server")
	}
	s.once.Do(s.start)
	if s.missing != "" {
		t.Skip(s.missing)
	}
	if s.err != nil {
		t.Fatal(s.err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.n++
	name := "t" + strconv.Itoa(s.n)
	ctx, cancel := context.WithTimeout(context.Background(), startTime)
	defer cancel()
	if err := s.exec(ctx, s, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	return db.Address{Kind: s.kind, Host: "127.0.0.1", Port: s.port, Database: name, User: user, Password: s.password, TLS: db.Plain}
}

var postgres = &server{
	kind: db.Postgres, env: "NOVA_TEST_PG", program: "postgres",
	folders: []string{"/opt/homebrew/opt/postgresql@*/bin/postgres", "/opt/homebrew/bin/postgres", "/usr/local/opt/postgresql@*/bin/postgres", "/usr/lib/postgresql/*/bin/postgres", "/usr/pgsql-*/bin/postgres"},
	prepare: func(s *server) ([]string, string, error) {
		pw, err := s.file("pw", s.password+"\n")
		if err != nil {
			return nil, "", err
		}
		data := filepath.Join(s.dir, "data")
		if err := s.run(filepath.Join(s.bin, "initdb"), "-D", data, "-U", user, "-A", "scram-sha-256", "--pwfile", pw, "-E", "UTF8", "--locale=C", "--no-sync"); err != nil {
			return nil, "", err
		}
		hba, err := s.file("data/pg_hba.conf", "host all "+Stranger+" 127.0.0.1/32 reject\nhost all all 127.0.0.1/32 scram-sha-256\n")
		if err != nil {
			return nil, "", err
		}
		args := []string{"-D", data, "-p", strconv.Itoa(s.port)}
		for _, x := range []string{
			"listen_addresses=127.0.0.1,::1", // nothing in the rules speaks of ::1
			"unix_socket_directories=", "hba_file=" + hba, "ssl=on", "ssl_cert_file=" + s.dir + "/cert.pem", "ssl_key_file=" + s.dir + "/key.pem",
			"shared_buffers=16MB", "max_connections=30", "max_wal_senders=0", "wal_level=minimal", "fsync=off", "full_page_writes=off", "autovacuum=off", "max_worker_processes=2", "jit=off",
		} {
			args = append(args, "-c", x)
		}
		return args, "QUIT", nil // ends at once and gives its shared memory back
	},
	exec: func(ctx context.Context, s *server, statement string) error {
		c, err := pgconn.Connect(ctx, fmt.Sprintf("host=127.0.0.1 port=%d user=%s password=%s dbname=postgres sslmode=disable application_name=dbtest", s.port, user, s.password))
		if err != nil {
			return err
		}
		defer c.Close(ctx)
		_, err = c.Exec(ctx, statement).ReadAll()
		return err
	},
}

var mysql = &server{
	kind: db.MySQL, env: "NOVA_TEST_MYSQL", program: "mysqld",
	folders: []string{"/usr/local/mysql/bin/mysqld", "/opt/homebrew/opt/mysql*/bin/mysqld", "/opt/homebrew/opt/mariadb*/bin/mariadbd", "/usr/sbin/mariadbd", "/usr/sbin/mysqld"},
	prepare: func(s *server) ([]string, string, error) {
		data := filepath.Join(s.dir, "data")
		maria := strings.HasPrefix(filepath.Base(s.program), "maria")
		small := []string{"--innodb-buffer-pool-size=16M"}
		var err error
		if maria {
			tool := filepath.Join(s.bin, "mariadb-install-db")
			if _, no := os.Stat(tool); no != nil {
				tool = "/usr/bin/mariadb-install-db"
			}
			err = s.run(tool, "--no-defaults", "--datadir="+data, "--auth-root-authentication-method=normal", "--skip-test-db")
		} else {
			err = s.run(s.program, append([]string{"--no-defaults", "--initialize-insecure", "--datadir=" + data, "--performance-schema=OFF"}, small...)...)
		}
		if err != nil {
			return nil, "", err
		}
		first, err := s.file("first.sql", "CREATE USER '"+user+"'@'%' IDENTIFIED BY '"+s.password+"';\nGRANT ALL ON *.* TO '"+user+"'@'%' WITH GRANT OPTION;\n")
		if err != nil {
			return nil, "", err
		}
		args := append([]string{"--no-defaults", "--datadir=" + data, "--port=" + strconv.Itoa(s.port), "--bind-address=127.0.0.1", "--socket=" + s.dir + "/m.sock", "--pid-file=" + s.dir + "/m.pid",
			"--init-file=" + first, "--skip-name-resolve", "--skip-log-bin", "--innodb-flush-log-at-trx-commit=0", "--max-connections=30", "--table-open-cache=200",
			"--ssl-ca=" + s.dir + "/ca.pem", "--ssl-cert=" + s.dir + "/cert.pem", "--ssl-key=" + s.dir + "/key.pem"}, small...)
		// Locks and statement digests are looked at by tests, so the statistics
		// are on, with little room.
		for _, x := range []string{"=ON", "-max-table-instances=400", "-max-table-handles=400", "-max-metadata-locks=1000", "-max-thread-instances=100", "-digests-size=500",
			"-max-digest-length=1024", "-events-statements-history-long-size=100", "-events-stages-history-long-size=1", "-events-waits-history-long-size=1", "-events-transactions-history-long-size=1",
			"-max-mutex-instances=1000", "-max-rwlock-instances=1000", "-max-cond-instances=200", "-max-file-instances=500", "-max-socket-instances=50"} {
			args = append(args, "--performance-schema"+x)
		}
		// MariaDB has these off, MySQL on.
		args = append(args, "--performance-schema-instrument=wait/lock/metadata/sql/mdl=ON", "--performance-schema-consumer-statements-digest=ON")
		if !maria {
			args = append(args, "--mysqlx=OFF")
		} else {
			args = append(args, "--character-set-server=utf8mb4") // as every MySQL has it, and every database that NOVA makes
		}
		return args, "KILL", nil
	},
	exec: func(ctx context.Context, s *server, statement string) error {
		c := my.NewConfig()
		c.Net, c.Addr, c.User, c.Passwd = "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(s.port)), user, s.password
		c.Logger = &my.NopLogger{}
		conn, err := my.NewConnector(c)
		if err != nil {
			return err
		}
		d := sql.OpenDB(conn)
		defer d.Close()
		_, err = d.ExecContext(ctx, statement)
		return err
	},
}
