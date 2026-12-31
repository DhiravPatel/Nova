// Package recipe holds what the Engine Broker and the Privileged Helper both
// know about databases: the kinds and versions NOVA installs, the settings
// that follow from the memory, the names that are accepted, and the exact
// words of every command and statement. It only computes; it runs nothing.
//
// To review it: names.go decides what may appear in a command, tools.go has
// all commands, statements.go all statements.
package recipe

import (
	"regexp"
	"slices"
	"strings"
)

// Kinds. The first three are those of package db.
const (
	Postgres = "postgresql"
	MySQL    = "mysql"
	MariaDB  = "mariadb"
	Valkey   = "valkey"
	Redis    = "redis"
	MongoDB  = "mongodb"
)

// Image is one version that NOVA installs as a container.
type Image struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`    // for people
	Version string `json:"version"` // the tag; the engine resolves it to a digest
	Image   string `json:"image"`   // with registry, without tag
	// Until is the end of support by its makers, "" if they name no day.
	Until string `json:"until"`
	Port  int    `json:"port"` // inside
	Data  string `json:"data"` // folder inside that the volume is mounted on
	// NeedsMB is the smallest memory limit.
	NeedsMB int `json:"needsMB"`
	// Admin is the account with all rights that the image creates.
	Admin string `json:"admin"`
	// Check tells by its exit code whether the database answers.
	Check []string `json:"check"`
	// Variables are the names in the environment, never with a password.
	Variables []string `json:"variables"`

	// SecretOwner is the account inside that reads the file with the password:
	// 0 where the image reads it before it gives its rights away.
	SecretOwner int `json:"-"`
	// Rights are the only capabilities; the images start as root, hand their
	// folders over and change to their own account.
	Rights []string `json:"-"`
	// StopSec is the time to write everything down when stopping.
	StopSec int `json:"-"`
	// Digits is the variable in which the image names its exact version.
	Digits string `json:"-"`
}

// Where files of NOVA lie inside a container.
const (
	SecretFile = "/etc/nova/password" //nolint:gosec // a name, not a secret
	ServerFile = "/etc/nova/server.conf"
)

var baseRights = []string{"CHOWN", "DAC_OVERRIDE", "FOWNER", "SETGID", "SETUID"}

// Images is the closed list, the newest version of a kind first. Days of
// support were read from the makers' tables in December 2026. Redis ends each
// 8.x with the next one, so the tag 8 has no day of its own.
var Images = slices.Concat(
	// From 18 on the image keeps its data one folder higher, by version.
	postgres("18", "/var/lib/postgresql", "2030-11-14"),
	postgres("17", "/var/lib/postgresql/data", "2029-11-08"),
	postgres("16", "/var/lib/postgresql/data", "2028-11-09"),
	[]Image{{Kind: MySQL, Name: "MySQL", Version: "8.4", Image: "docker.io/library/mysql", Until: "2032-04-30", Port: 3306, Data: "/var/lib/mysql", NeedsMB: 512, Admin: "root",
		Check:     []string{"mysqladmin", "--host=127.0.0.1", "--silent", "ping"}, // an unknown account is an answer, too
		Variables: []string{"MYSQL_ROOT_PASSWORD_FILE"}, Rights: baseRights, StopSec: 120, Digits: "MYSQL_VERSION"}},
	mariadb("11.8", "2028-06-04"),
	mariadb("11.4", "2029-05-29"),
	memory(Valkey, "Valkey", "9", "docker.io/valkey/valkey", "2031-11-19", "valkey-cli", "VALKEY_VERSION"),
	memory(Valkey, "Valkey", "8", "docker.io/valkey/valkey", "2030-03-31", "valkey-cli", "VALKEY_VERSION"),
	memory(Redis, "Redis", "8", "docker.io/library/redis", "", "redis-cli", "REDIS_VERSION"),
	[]Image{{Kind: MongoDB, Name: "MongoDB", Version: "8.0", Image: "docker.io/library/mongo", Until: "2029-10-31", Port: 27017, Data: "/data/db", NeedsMB: 768, Admin: "nova_root",
		// By this name only the final server answers, not the one that sets it up.
		Check:     []string{"mongosh", "--quiet", "--norc", "--eval", "db.hello().ok", "mongodb://database:27017/admin"},
		Variables: []string{"MONGO_INITDB_ROOT_USERNAME", "MONGO_INITDB_ROOT_PASSWORD_FILE"}, SecretOwner: 999, Rights: baseRights, StopSec: 120, Digits: "MONGO_VERSION"}},
)

func postgres(version, data, until string) []Image {
	return []Image{{Kind: Postgres, Name: "PostgreSQL", Version: version, Image: "docker.io/library/postgres", Until: until, Port: 5432, Data: data, NeedsMB: 256, Admin: "postgres",
		// While it is being set up the server listens only on its socket.
		Check:     []string{"pg_isready", "--quiet", "--host=127.0.0.1", "--username=postgres", "--dbname=postgres"},
		Variables: []string{"POSTGRES_PASSWORD_FILE"}, Rights: baseRights, StopSec: 120, Digits: "PG_VERSION"}}
}

func mariadb(version, until string) []Image {
	return []Image{{Kind: MariaDB, Name: "MariaDB", Version: version, Image: "docker.io/library/mariadb", Until: until, Port: 3306, Data: "/var/lib/mysql", NeedsMB: 256, Admin: "root",
		Check:     []string{"healthcheck.sh", "--connect", "--innodb_initialized"},
		Variables: []string{"MARIADB_ROOT_PASSWORD_FILE"}, Rights: baseRights, StopSec: 120, Digits: "MARIADB_VERSION"}}
}

func memory(kind, name, version, image, until, client, digits string) []Image {
	return []Image{{Kind: kind, Name: name, Version: version, Image: image, Until: until, Port: 6379, Data: "/data", NeedsMB: 64, Admin: "default",
		// This account can do nothing but ask whether somebody is there.
		Check:     []string{client, "-e", "--no-auth-warning", "--user", prober, "--pass", "none", "ping"},
		Variables: []string{}, Rights: append([]string{"SETPCAP", "KILL"}, baseRights...), StopSec: 60, Digits: digits}}
}

// Find returns the entry of the list.
func Find(kind, version string) (Image, bool) {
	i := slices.IndexFunc(Images, func(x Image) bool { return x.Kind == kind && x.Version == version })
	if i < 0 {
		return Image{}, false
	}
	return Images[i], true
}

// ---- Recognising -----------------------------------------------------------

type family struct {
	kind   string
	images []string // last part of the name
	digits []string // variables with the version that the usual images set
	port   int
	access []string // variables that hold access data
}

// MariaDB comes before MySQL, because its images know both words.
var families = []family{
	{Postgres, []string{"postgres", "postgresql", "postgis", "pgvector", "timescaledb"}, []string{"PG_VERSION", "PG_MAJOR"}, 5432,
		[]string{"POSTGRES_USER", "POSTGRES_PASSWORD", "POSTGRES_PASSWORD_FILE", "POSTGRES_DB", "POSTGRESQL_USERNAME", "POSTGRESQL_PASSWORD", "POSTGRESQL_POSTGRES_PASSWORD", "POSTGRESQL_DATABASE"}},
	{MariaDB, []string{"mariadb"}, []string{"MARIADB_VERSION"}, 3306, mysqlAccess},
	{MySQL, []string{"mysql", "mysql-server"}, []string{"MYSQL_VERSION"}, 3306, mysqlAccess},
	{Valkey, []string{"valkey"}, []string{"VALKEY_VERSION"}, 6379, []string{"VALKEY_PASSWORD"}},
	{Redis, []string{"redis"}, []string{"REDIS_VERSION"}, 6379, []string{"REDIS_PASSWORD"}},
	{MongoDB, []string{"mongo", "mongodb", "mongodb-community-server"}, []string{"MONGO_VERSION"}, 27017,
		[]string{"MONGO_INITDB_ROOT_USERNAME", "MONGO_INITDB_ROOT_PASSWORD", "MONGO_INITDB_ROOT_PASSWORD_FILE", "MONGO_INITDB_DATABASE", "MONGODB_INITDB_ROOT_USERNAME", "MONGODB_INITDB_ROOT_PASSWORD"}},
}

var mysqlAccess = []string{"MYSQL_ROOT_PASSWORD", "MYSQL_ROOT_PASSWORD_FILE", "MYSQL_USER", "MYSQL_PASSWORD", "MYSQL_PASSWORD_FILE", "MYSQL_DATABASE",
	"MARIADB_ROOT_PASSWORD", "MARIADB_ROOT_PASSWORD_FILE", "MARIADB_USER", "MARIADB_PASSWORD", "MARIADB_PASSWORD_FILE", "MARIADB_DATABASE"}

// Known is what an image and its variables say about a container.
type Known struct {
	Kind, Version string
	Port          int      // the usual one inside
	Access        []string // names of variables that are set, never values
}

var digits = regexp.MustCompile(`^(?:[0-9]+:)?v?([0-9]+(?:\.[0-9]+){0,3})`)

// Digits takes the plain version out of "1:11.8.2+maria~ubu2404".
func Digits(s string) string {
	if m := digits.FindStringSubmatch(s); m != nil {
		return m[1]
	}
	return ""
}

// Recognise needs two signs: the name of the image, or the variable that the
// usual images set together with the port they open. A tool built on such an
// image opens no port and is no database.
func Recognise(image string, env []string, opens func(port int) bool) (k Known, ok bool) {
	name, _, _ := strings.Cut(image, "@")
	name = strings.ToLower(name[strings.LastIndexByte(name, '/')+1:])
	name, tag, _ := strings.Cut(name, ":")
	value := func(want string) string {
		for _, e := range env {
			if n, v, _ := strings.Cut(e, "="); n == want {
				return v
			}
		}
		return ""
	}
	for _, f := range families {
		if !opens(f.port) {
			continue
		}
		version := ""
		for _, d := range f.digits {
			if version == "" {
				version = Digits(value(d))
			}
		}
		if !slices.Contains(f.images, name) && version == "" {
			continue
		}
		if version == "" {
			version = Digits(tag)
		}
		k = Known{Kind: f.kind, Version: version, Port: f.port, Access: []string{}}
		for _, a := range f.access {
			if value(a) != "" {
				k.Access = append(k.Access, a)
			}
		}
		return k, true
	}
	return k, false
}
