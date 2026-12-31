package recipe

import (
	"strconv"
	"strings"

	"github.com/nova-desktop/nova/internal/fault"
)

// Sizes that a person chooses between. Core turns them into memory.
const (
	Small  = "small"
	Normal = "normal"
	Large  = "large"
)

const mostMB = 1 << 20 // 1 TB

// Setting is one value for the server, in the database's own words.
type Setting struct{ Name, Value string }

// Tune derives the settings from the memory that the database may use. The
// databases' own defaults are made for tiny machines, or for a server of their
// own.
func Tune(kind, size string, memoryMB int) ([]Setting, error) {
	conn := map[string]int{Small: 50, Normal: 100, Large: 200}[size]
	if conn == 0 {
		return nil, fault.Invalid("size", "Choose small, normal or large.")
	}
	if memoryMB < 64 || memoryMB > mostMB {
		return nil, fault.Invalid("memoryMB", "This is not a usable amount of memory.")
	}
	mb := func(n int) string { return strconv.Itoa(n) + "MB" }
	m := func(n int) string { return strconv.Itoa(n) + "M" }
	n := strconv.Itoa
	switch kind {
	case Postgres:
		shared := memoryMB / 4
		return []Setting{
			{"max_connections", n(conn)},
			{"shared_buffers", mb(shared)},
			{"effective_cache_size", mb(memoryMB * 3 / 4)},
			{"maintenance_work_mem", mb(min(max(memoryMB/16, 16), 1024))},
			// Several steps of a query may each take this much.
			{"work_mem", mb(max((memoryMB-shared)/(conn*3), 1))},
			{"password_encryption", "scram-sha-256"},
		}, nil
	case MySQL:
		pool := memoryMB / 2
		if memoryMB < 1024 {
			pool = memoryMB / 4 // the server itself takes some 300 MB
		}
		l := []Setting{
			{"max_connections", n(conn)},
			{"innodb_buffer_pool_size", m(pool)},
			{"innodb_redo_log_capacity", m(min(max(pool/2, 100), 4096))},
			// The change log is only needed for replicas and moments in time, and
			// would fill the disk for 30 days.
			{"disable_log_bin", ""},
			{"mysqlx", "OFF"}, // a second port that nobody asked for
		}
		if memoryMB < 1024 {
			l = append(l, Setting{"performance_schema", "OFF"})
		}
		return l, nil
	case MariaDB:
		pool := memoryMB / 2
		return []Setting{
			{"max_connections", n(conn)},
			{"innodb_buffer_pool_size", m(pool)},
			{"innodb_log_file_size", m(min(max(pool/4, 48), 2048))},
		}, nil
	case Valkey, Redis:
		// Saving copies the memory that changes meanwhile, so some stays free.
		return []Setting{{"maxmemory", strconv.Itoa(memoryMB*7/10) + "mb"}, {"maxmemory-policy", "noeviction"}, {"appendonly", "yes"}}, nil
	case MongoDB:
		cache := max(float64(memoryMB-256)/2048, 0.25) // what it takes by itself, but of the limit
		return []Setting{{"wiredTigerCacheSizeGB", strconv.FormatFloat(cache, 'f', 2, 64)}}, nil
	}
	return nil, fault.Invalid("kind", "NOVA does not know this kind of database.")
}

// Args writes the settings as arguments of the server in a container.
func Args(kind string, l []Setting) []string {
	out := []string{}
	for _, s := range l {
		switch {
		case kind == Postgres:
			out = append(out, "-c", s.Name+"="+s.Value)
		case s.Value == "":
			out = append(out, "--"+strings.ReplaceAll(s.Name, "_", "-"))
		default:
			out = append(out, "--"+s.Name+"="+s.Value)
		}
	}
	return out
}

// File writes the settings as a file for a server of the system.
func File(kind string, l []Setting) string {
	var b strings.Builder
	b.WriteString("# Written by NOVA. It is removed together with the database.\n")
	if kind == MariaDB || kind == MySQL {
		b.WriteString("[mysqld]\n")
	}
	for _, s := range l {
		switch kind {
		case Postgres:
			b.WriteString(s.Name + " = '" + s.Value + "'\n")
		case Valkey, Redis:
			b.WriteString(s.Name + " " + s.Value + "\n")
		default:
			b.WriteString(s.Name + " = " + s.Value + "\n")
		}
	}
	return b.String()
}
