// Package paths names every place that NOVA uses on the server.
package paths

import (
	"os"
	"path/filepath"
)

type Dirs struct {
	State  string // records and keys, only for Core
	Run    string // sockets
	Config string
	Lib    string // programs and the interface, written only by the Updater
	Dev    bool
}

func System() Dirs {
	return Dirs{State: "/var/lib/nova", Run: "/run/nova", Config: "/etc/nova", Lib: "/usr/lib/nova"}
}

// Dev puts everything below one folder. Sockets go to a short path, because
// their length is limited.
func Dev(root string) Dirs {
	return Dirs{State: filepath.Join(root, "state"), Run: filepath.Join(root, "run"), Config: filepath.Join(root, "etc"), Lib: filepath.Join(root, "lib"), Dev: true}
}

// FromEnv is System unless a development root is named.
func FromEnv() Dirs {
	if r := os.Getenv("NOVA_DEV_ROOT"); r != "" {
		return Dev(r)
	}
	return System()
}

func (d Dirs) Records() string      { return filepath.Join(d.State, "core", "records.db") }
func (d Dirs) EventsDB() string     { return filepath.Join(d.State, "core", "events.db") }
func (d Dirs) Core() string         { return filepath.Join(d.State, "core") }
func (d Dirs) TicketKey() string    { return filepath.Join(d.State, "keys", "ticket.key") }
func (d Dirs) MasterKey() string    { return filepath.Join(d.State, "keys", "master.key") }
func (d Dirs) TicketPublic() string { return filepath.Join(d.Config, "ticket.pub") }

func (d Dirs) CoreSocket() string   { return filepath.Join(d.Run, "core.sock") }
func (d Dirs) HelperSocket() string { return filepath.Join(d.Run, "helper.sock") }
func (d Dirs) BrokerSocket() string { return filepath.Join(d.Run, "broker.sock") }
func (d Dirs) WorkerSocket(account string) string {
	return filepath.Join(d.Run, "worker-"+account+".sock")
}
