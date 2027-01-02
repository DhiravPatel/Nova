package install

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"time"

	_ "modernc.org/sqlite" // the audit log for the export

	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/fault"
	web "github.com/nova-desktop/nova/internal/helper/entrance"
	"github.com/nova-desktop/nova/internal/helper/safety"
	"github.com/nova-desktop/nova/internal/paths"
)

// What happens to NOVA's data. There is no choice that deletes something of
// the person.
const (
	KeepData   = "keep"
	ExportData = "export"
	DeleteData = "delete"
)

const exportStep = "Export settings and the audit log"

type RemoveOptions struct {
	Data     string // keep, export (then deleted) or delete
	KeepDays int
	Yes      bool // no question; for scripts
	ExportTo string
}

// Remove takes NOVA off the server (INS-16). It reads the install record and
// nothing else, and a second run goes on where an interrupted one ended.
func Remove(ctx context.Context, d paths.Dirs, o RemoveOptions, in io.Reader, out io.Writer) error {
	switch o.Data {
	case "":
		o.Data = KeepData
	case KeepData, ExportData, DeleteData:
	default:
		return fault.Invalid("data", "Choose keep, export or delete.")
	}
	if o.KeepDays < 1 || o.KeepDays > 365 {
		return fault.Invalid("keep-days", "Enter a number of days from 1 to 365.")
	}
	if os.Getuid() != 0 {
		return fault.Spec("INS-03-E1").WithDetail("sudo nova remove")
	}
	rec, err := LoadRecord(d)
	if err != nil {
		return err
	}
	if rec == nil {
		return fault.New(404, "NO-RECORD", "There is no install record on this server, so NOVA does not know what belongs to it.", "If the package is still there, remove it with the package manager.")
	}
	host, _ := os.Hostname()
	if rec.Removing != "" {
		fmt.Fprintln(out, fault.Spec("INS-16-E2").Message)
		if o.Data != rec.Removing && !o.Yes {
			fmt.Fprintf(out, "The first run chose %q for the data; this one chooses %q.\n", rec.Removing, o.Data)
		}
	}
	plan(rec, o, d.State, out)
	if !o.Yes {
		fmt.Fprintf(out, "\nType the name of this server (%s) to remove NOVA: ", host)
		s, _ := bufio.NewReader(in).ReadString('\n')
		if strings.TrimSpace(s) != host {
			fmt.Fprintln(out, fault.Spec("INS-03-E3").Message)
			return nil
		}
	}
	begin := time.Now()
	apps := runningApps(ctx)
	r := &remover{ctx: ctx, d: d, o: o, rec: rec, out: out, apps: apps}
	rec.Removing = o.Data
	if err := rec.Save(d); err != nil {
		return err
	}
	_, _ = Run(ctx, 5*time.Second, nil, "/usr/bin/logger", "-t", "nova", "NOVA "+rec.Version+" is being removed by "+who()+", data: "+o.Data)
	for _, s := range []struct {
		title string
		do    func() error
	}{
		{"Stop the parts of NOVA", r.stop},
		{exportStep, r.export},
		{"Hand the web server over to itself", r.entrance},
		{"Remove the package source", r.source},
		{"Remove NOVA's data", r.data},
		{"Remove the accounts", r.accounts},
		{"Remove the package", r.pack}, // last, because it brings the program for a second run
	} {
		if s.title == exportStep && o.Data != ExportData {
			continue
		}
		if err := s.do(); err != nil {
			if f := new(fault.Fault); errors.As(err, &f) {
				return f
			}
			return fault.Spec("INS-16-E2").WithDetail(s.title + ": " + err.Error())
		}
		fmt.Fprintln(out, "  done    "+s.title)
		if err := r.stillThere(); err != nil {
			return err
		}
	}
	_, _ = Run(ctx, 5*time.Second, nil, "/usr/bin/logger", "-t", "nova", "NOVA "+rec.Version+" was removed; "+fmt.Sprint(len(apps))+" services keep running")
	fmt.Fprintf(out, "\nNOVA was removed in %d seconds. %d services of this server run as before.\n", int(time.Since(begin).Seconds())+1, len(apps))
	if r.web.Len() > 0 {
		fmt.Fprintf(out, "\n%s\n", r.web.String())
	}
	switch o.Data {
	case KeepData:
		fmt.Fprintf(out, "Its records stay in %s until %s. Installing NOVA again before that brings back people, settings and history.\nTo delete them now: sudo systemctl start nova-kept-data.service\n",
			d.State, time.Now().AddDate(0, 0, o.KeepDays).Format("2 January 2006"))
	case ExportData:
		fmt.Fprintln(out, "The export is in "+r.exported+". Only root can read it.")
	}
	return nil
}

func plan(rec *Record, o RemoveOptions, state string, out io.Writer) {
	fmt.Fprintln(out, "This will be removed:")
	fmt.Fprintf(out, "  - the programs and services of NOVA %s (%d files)\n", rec.Version, len(rec.Left("file")))
	fmt.Fprintln(out, "  - the accounts "+strings.Join(rec.Left("account"), ", "))
	if s := rec.Left("source"); len(s) > 0 {
		fmt.Fprintln(out, "  - the package source: "+strings.Join(s, ", "))
	}
	switch o.Data {
	case KeepData:
		fmt.Fprintf(out, "  - NOVA's records, but only after %d days (choose --data delete or --data export otherwise)\n", o.KeepDays)
	case ExportData:
		fmt.Fprintln(out, "  - NOVA's records, after settings and the audit log were exported to a file")
	case DeleteData:
		fmt.Fprintln(out, "  - NOVA's records: people, settings, history and the audit log. This cannot be undone.")
	}
	fmt.Fprintln(out, "Terminals that are open in NOVA end.")
	fmt.Fprintln(out, "\nThis stays exactly as it is:")
	fmt.Fprintln(out, "  - your projects, containers, databases, websites and their data")
	fmt.Fprintln(out, "  - services, timers and web server files, also those that you created with NOVA")
	fmt.Fprintln(out, "  - addresses of websites, with their settings and certificates in /etc/nova-entrance and static releases in /var/lib/nova-sites")
	fmt.Fprintln(out, "  - SSH, the firewall and the accounts of people")
	if _, err := os.Stat(filepath.Join(state, "helper", "firewall", "rules.nft")); err == nil {
		fmt.Fprintln(out, "\nDoors that you closed or limited in NOVA stay so only until the next restart of the server. After that, other rules decide alone.")
		fmt.Fprintln(out, "To keep these rules, copy them before: sudo cp "+filepath.Join(state, "helper", "firewall", "rules.nft")+" /root/")
	}
	if l := projectPrograms("/sys/fs/cgroup"); len(l) > 0 {
		fmt.Fprintf(out, "\nThese accounts run programs of projects now, started in NOVA: %s.\n", strings.Join(l, ", "))
		fmt.Fprintln(out, "They run on, but nothing starts them again after a restart of the server. Each account can end its own at any time:")
		fmt.Fprintln(out, "  systemctl --user stop 'nova-part-*'")
	}
	fmt.Fprintln(out, "\nBackups that NOVA made stay too. Keep the backup key: without it nobody can read them.")
}

// projectPrograms names the accounts whose own service manager runs programs of
// projects, with their number: "robin (2)".
func projectPrograms(cgroups string) []string {
	l, _ := filepath.Glob(filepath.Join(cgroups, "user.slice/user-*.slice/user@*.service/app.slice/nova-part-*.service"))
	count := map[string]int{}
	for _, p := range l {
		_, id, _ := strings.Cut(filepath.Base(filepath.Dir(filepath.Dir(p))), "@")
		id = strings.TrimSuffix(id, ".service")
		if u, err := user.LookupId(id); err == nil {
			id = u.Username
		}
		count[id]++
	}
	out := make([]string, 0, len(count))
	for _, name := range slices.Sorted(maps.Keys(count)) {
		out = append(out, fmt.Sprintf("%s (%d)", name, count[name]))
	}
	return out
}

type remover struct {
	ctx      context.Context
	d        paths.Dirs
	o        RemoveOptions
	rec      *Record
	out      io.Writer
	apps     []string
	exported string
	web      bytes.Buffer // about the addresses
}

func (r *remover) gone(kind, name string) error {
	if it := r.rec.find(kind, name); it != nil {
		it.Gone = true
	}
	return r.rec.Save(r.d)
}

// stop ends first what watches and starts things, then what serves them.
func (r *remover) stop() error {
	k := safety.Here()
	k.Dir = filepath.Join(r.d.State, "helper", "safety")
	back, err := k.ReturnAll(r.ctx, who())
	for _, b := range back {
		fmt.Fprintln(r.out, "  Nobody had confirmed this change yet, so the state from before is back: "+b)
	}
	if err != nil { // NOVA can still go; the person has to look
		fmt.Fprintln(r.out, "  A change that nobody had confirmed could not be taken back completely. Check SSH and the firewall: "+err.Error())
	}
	patterns := []string{"nova-updater-resume.service", "nova-updater.service", "nova-updater-watch.service", "nova-helper.socket", "nova-helper.service",
		"nova-core.socket", "nova-core.service", "nova-web.service", "nova-private.service", "nova-preview.service", "nova-broker.socket", "nova-broker.service",
		"nova-sender.socket", "nova-sender.service", "nova-data.socket", "nova-data.service", "nova-names.socket", "nova-names.service",
		"nova-builder.socket", "nova-builder-narrow.socket", "nova-builder@*.service", "nova-builder-narrow@*.service", "nova-builder-border.service", "novabuild.slice", "nova-setup.service"}
	for _, u := range patterns {
		_, _ = Systemctl(r.ctx, "stop", u) // units that do not exist are no error here
	}
	_, _ = Systemctl(r.ctx, "stop", "nova-worker@*.socket", "nova-worker@*.service", "nova-updater-check@*.service")
	// Shells outlive their worker on purpose; now they end as well.
	groups, _ := filepath.Glob("/sys/fs/cgroup/system.slice/*/nova-worker@*.service/cgroup.kill")
	for _, g := range groups {
		_ = os.WriteFile(g, []byte("1"), 0)
	}
	for _, u := range r.rec.Left("unit") {
		_, _ = Systemctl(r.ctx, "disable", "--no-reload", u) // removing the package reloads once for all
		if err := r.gone("unit", u); err != nil {
			return err
		}
	}
	return nil
}

// entrance lets the addresses that NOVA set up work on without it. What it
// says is printed at the end, where people read it.
func (r *remover) entrance() error {
	return web.Leave(r.ctx, r.o.Data != KeepData, &r.web)
}

func (r *remover) source() error {
	for _, f := range r.rec.Left("source") {
		if err := remove(f); err != nil {
			return err
		}
		if err := r.gone("source", f); err != nil {
			return err
		}
	}
	return nil
}

func (r *remover) export() error {
	if r.exported = r.o.ExportTo; r.exported == "" {
		r.exported = "/root/nova-export-" + time.Now().UTC().Format("20060102-150405") + ".tar.gz"
	}
	return Export(r.ctx, r.d, r.exported)
}

func (r *remover) data() error {
	if r.o.Data == KeepData {
		// Files must not belong to an account number that somebody else gets.
		if err := chownAll(r.d.State, 0, 0); err != nil {
			return err
		}
		return r.keepUntil(time.Now().AddDate(0, 0, r.o.KeepDays))
	}
	return errors.Join(os.RemoveAll(r.d.Core()), os.RemoveAll(filepath.Dir(r.d.TicketKey())), os.RemoveAll(filepath.Join(r.d.State, "updater")))
}

// keepUntil leaves one ordinary timer that deletes the kept data and itself.
func (r *remover) keepUntil(t time.Time) error {
	service := "[Unit]\nDescription=Delete the kept data of NOVA, which was removed from this server\n\n[Service]\nType=oneshot\n" +
		"ExecStart=/usr/bin/rm -rf " + r.d.State + " " + r.d.Config + "\n" +
		"ExecStart=/usr/bin/rm -f " + keptService + " " + keptTimer + " " + keptStamp + " /etc/systemd/system/timers.target.wants/nova-kept-data.timer\n"
	timer := "[Unit]\nDescription=Delete the kept data of NOVA after the chosen time\n\n[Timer]\nOnCalendar=" +
		t.UTC().Format("2006-01-02 15:04:05") + " UTC\nPersistent=true\n\n[Install]\nWantedBy=timers.target\n"
	if err := errors.Join(WriteFile(keptService, []byte(service), 0o644), WriteFile(keptTimer, []byte(timer), 0o644)); err != nil {
		return err
	}
	if _, err := Systemctl(r.ctx, "daemon-reload"); err != nil {
		return err
	}
	_, err := Systemctl(r.ctx, "enable", "--now", filepath.Base(keptTimer))
	return err
}

func (r *remover) accounts() error {
	for _, a := range r.rec.Left("account") {
		if _, err := user.Lookup(a); err == nil {
			if _, err := Run(r.ctx, 30*time.Second, nil, "/usr/sbin/userdel", a); err != nil {
				return err
			}
		}
		if _, err := user.LookupGroup(a); err == nil {
			if _, err := Run(r.ctx, 30*time.Second, nil, "/usr/sbin/groupdel", a); err != nil {
				return err
			}
		}
		if err := r.gone("account", a); err != nil {
			return err
		}
	}
	return nil
}

func (r *remover) pack() (err error) {
	if name := r.rec.Left("package"); len(name) > 0 {
		env := []string{"NOVA_REMOVE=" + r.o.Data}
		switch PackageManager(r.ctx, name[0]) {
		case "dpkg":
			if err = lockDpkg(r.ctx, r.out); err == nil {
				_, err = Run(r.ctx, 5*time.Minute, append(env, "DPKG_FRONTEND_LOCKED=1"), "/usr/bin/dpkg", "--purge", name[0])
			}
		case "rpm":
			_, err = Run(r.ctx, 5*time.Minute, env, "/usr/bin/rpm", "-e", name[0])
		}
		if err != nil {
			return err
		}
	}
	_, _ = Systemctl(r.ctx, "daemon-reload")
	_, _ = Systemctl(r.ctx, "reset-failed", "nova-*")
	_, _ = Systemctl(r.ctx, "stop", "nova.slice") // empty now, but it would stay until the next start
	// Proofs for certificates; the settings of the web server stay, websites use them.
	if err := errors.Join(os.RemoveAll(r.d.Run), os.RemoveAll(r.d.Lib), os.RemoveAll(entrance.ProofRoot),
		os.RemoveAll("/run/nova-builder"), os.RemoveAll("/run/systemd/system.control/novabuild.slice.d")); err != nil {
		return err
	}
	if r.o.Data != KeepData {
		return errors.Join(os.RemoveAll(r.d.State), os.RemoveAll(r.d.Config))
	}
	for i := range r.rec.Items {
		r.rec.Items[i].Gone = true
	}
	r.rec.Removing = ""
	return r.rec.Save(r.d)
}

type unitLine struct {
	Unit string `json:"unit"`
}

// runningApps lists the services that run now and are not part of NOVA.
func runningApps(ctx context.Context) []string {
	s, err := Systemctl(ctx, "list-units", "--type=service", "--state=running", "--output=json", "--no-pager")
	if err != nil {
		return nil
	}
	var l []unitLine
	if json.Unmarshal([]byte(s), &l) != nil {
		return nil
	}
	var out []string
	for _, u := range l {
		if strings.HasPrefix(u.Unit, "nova-") || strings.HasPrefix(u.Unit, "user@") {
			continue
		}
		// A task that ends by itself is not an application.
		if t, _ := Systemctl(ctx, "show", "--property=Type", "--value", "--", u.Unit); strings.TrimSpace(t) == "oneshot" {
			continue
		}
		out = append(out, u.Unit)
	}
	return out
}

// stillThere stops the removal at the first application that is missing.
func (r *remover) stillThere() error {
	for try := 0; ; try++ {
		now := runningApps(r.ctx)
		var lost []string
		for _, a := range r.apps {
			if !slices.Contains(now, a) {
				// Services that are started on demand may end by themselves.
				if s, _ := Systemctl(r.ctx, "show", "--property=Result", "--value", "--", a); strings.TrimSpace(s) != "success" {
					lost = append(lost, a)
				}
			}
		}
		if len(lost) == 0 {
			return nil
		}
		if try == 5 {
			log, _ := Run(r.ctx, 20*time.Second, nil, "/usr/bin/journalctl", "-u", lost[0], "-n", "20", "--no-pager", "-o", "short")
			fmt.Fprintf(r.out, "\n%s does not run any more. Its last lines:\n%s\n", strings.Join(lost, ", "), log)
			return fault.Spec("INS-16-E3").WithDetail(strings.Join(lost, ", "))
		}
		time.Sleep(time.Second)
	}
}

// Export writes settings and the audit log as lines of JSON into one archive
// that only root can read. Keys and secrets are not part of it.
func Export(ctx context.Context, d paths.Dirs, to string) (err error) {
	db, err := sql.Open("sqlite", "file:"+d.Records()+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	defer db.Close()
	f, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	z := gzip.NewWriter(f)
	t := tar.NewWriter(z)
	defer func() { err = errors.Join(err, t.Close(), z.Close(), f.Sync(), f.Close()) }()
	for _, table := range []string{"settings", "settings_history", "audit"} {
		b, err := dump(ctx, db, table)
		if err != nil {
			return err
		}
		h := &tar.Header{Name: "nova-export/" + table + ".jsonl", Mode: 0o600, Size: int64(len(b)), ModTime: time.Now()}
		if err := t.WriteHeader(h); err != nil {
			return err
		}
		if _, err := t.Write(b); err != nil {
			return err
		}
	}
	return nil
}

func dump(ctx context.Context, db *sql.DB, table string) ([]byte, error) {
	rows, err := db.QueryContext(ctx, `SELECT * FROM `+table) //nolint:gosec // names from the list above
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var out []byte
	for rows.Next() {
		vals, ptr := make([]any, len(cols)), make([]any, len(cols))
		for i := range vals {
			ptr[i] = &vals[i]
		}
		if err := rows.Scan(ptr...); err != nil {
			return nil, err
		}
		m := map[string]any{}
		for i, c := range cols {
			m[c] = vals[i]
		}
		b, err := json.Marshal(m)
		if err != nil {
			return nil, err
		}
		out = append(append(out, b...), '\n')
	}
	return out, rows.Err()
}
