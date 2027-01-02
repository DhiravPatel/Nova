package ports

import "slices"

// Kind is what a program is for people. The words belong to the interface.
type Kind struct {
	ID string `json:"id"`
	// Class is web, database, engine, remote, system or other.
	Class string `json:"class"`
}

const (
	Web      = "web"
	Database = "database"
	Engine   = "engine"
	Remote   = "remote"
	System   = "system"
	Other    = "other"
)

type known struct {
	Kind
	programs []string
	ports    []int // only believed if the program is not known
}

var table = []known{
	{Kind{"ssh", Remote}, []string{"sshd", "dropbear"}, []int{22}},
	{Kind{"postgres", Database}, []string{"postgres", "postmaster", "pgbouncer"}, []int{5432, 6432}},
	{Kind{"mysql", Database}, []string{"mysqld", "mariadbd"}, []int{3306, 33060}},
	{Kind{"redis", Database}, []string{"redis-server", "valkey-server", "keydb-server"}, []int{6379}},
	{Kind{"mongodb", Database}, []string{"mongod", "mongos"}, []int{27017}},
	{Kind{"memcached", Database}, []string{"memcached"}, []int{11211}},
	{Kind{"nats", Other}, []string{"nats-server"}, []int{4222}},
	{Kind{"kafka", Other}, nil, []int{9092}},
	{Kind{"names", System}, []string{"systemd-resolve", "named", "dnsmasq", "unbound"}, []int{53}},
	{Kind{"mail", System}, []string{"master", "exim4", "dovecot"}, []int{25, 465, 587, 143, 993, 110, 995}},
	{Kind{"printing", System}, []string{"cupsd"}, []int{631}},
	{Kind{"files", System}, []string{"smbd", "rpcbind", "rpc.mountd", "nfsd"}, []int{111, 139, 445, 2049}},
	{Kind{"engine", Engine}, []string{"dockerd", "containerd", "podman", "containerd-shim", "containerd-shim-runc-v2"}, []int{2375, 2376, 2377, 4243}},
	{Kind{"web-server", Web}, []string{"nginx", "apache2", "httpd", "caddy", "lighttpd", "traefik", "haproxy", "envoy"}, []int{80, 443}},
	{Kind{"node", Web}, []string{"node", "MainThread", "next-server", "vite", "bun", "deno", "esbuild"}, []int{3000, 3001, 4200, 5173, 5174, 4173, 4321, 24678}},
	{Kind{"python", Web}, []string{"python", "python3", "uvicorn", "gunicorn", "flask"}, []int{5000, 8000}},
	{Kind{"php", Web}, []string{"php", "php-fpm"}, nil},
	{Kind{"ruby", Web}, []string{"ruby", "puma"}, nil},
	{Kind{"java", Web}, []string{"java"}, []int{8080}},
	{Kind{"grafana", Web}, []string{"grafana", "grafana-server"}, nil},
	{Kind{"prometheus", Web}, []string{"prometheus"}, []int{9090}},
}

// KindOf recognises a program by its name, and only without a name by the
// port's usual use.
func KindOf(program string, port int) Kind {
	for _, k := range table {
		if program != "" && slices.Contains(k.programs, program) {
			return k.Kind
		}
	}
	if program == "" || program == "docker-proxy" {
		for _, k := range table {
			if slices.Contains(k.ports, port) {
				return k.Kind
			}
		}
	}
	return Kind{"program", Other}
}

// Delicate tells whether nobody in the internet should reach such a program:
// databases, stores and queues, tools for management, and shared folders.
func Delicate(k Kind) bool {
	return k.Class == Database || k.Class == Engine || slices.Contains([]string{"nats", "kafka", "grafana", "prometheus", "files", "printing"}, k.ID)
}
