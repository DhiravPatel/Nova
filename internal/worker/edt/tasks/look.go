package tasks

import (
	"bytes"
	"context"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/worker/prj"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// ports are those on which a program of the unit listens: one in its group of
// the kernel, or one that descends from its first program.
func ports(id string, first int) []int {
	out := []int{}
	for _, h := range unit.Holders() {
		if !slices.Contains(out, h.Port) && belongs(h.Pid, id, first) {
			out = append(out, h.Port)
		}
	}
	slices.Sort(out)
	return out
}

func belongs(pid int, id string, first int) bool {
	at := "/proc/" + strconv.Itoa(pid)
	if b, err := os.ReadFile(at + "/cgroup"); err == nil && bytes.Contains(b, []byte("nova-part-"+id+".service")) {
		return true
	}
	for range 30 {
		if pid == first {
			return true
		}
		b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		if err != nil || pid < 2 {
			return false
		}
		// The name in brackets can hold anything, so the end counts.
		w := strings.Fields(string(b[bytes.LastIndexByte(b, ')')+1:]))
		if len(w) < 2 {
			return false
		}
		pid, _ = strconv.Atoi(w[1])
	}
	return false
}

// most is the limit of memory for a task: half of the server, at least 512 MB.
func most() int64 {
	b, _ := os.ReadFile("/proc/meminfo")
	for l := range strings.SplitSeq(string(b), "\n") {
		if r, ok := strings.CutPrefix(l, "MemTotal:"); ok {
			kb, _ := strconv.ParseInt(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(r), "kB")), 10, 64)
			return max(512<<20, kb<<10/2)
		}
	}
	return 1 << 30
}

const watchedMax = 20_000

// Changes tells when a source file of a project changes, for repeating a task.
// It looks again and again, which works on every disk, and takes at most a
// twentieth of one processor.
func Changes(ctx context.Context, n safefs.Name, every time.Duration, send func(safefs.Name) error) error {
	d, err := safefs.Open(n)
	if err != nil {
		return safefs.Fault(err, n)
	}
	defer d.Close()
	before, took := files(ctx, d)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(max(every, 20*took)):
		}
		var now map[safefs.Name]string
		if now, took = files(ctx, d); ctx.Err() != nil {
			return ctx.Err()
		}
		found := safefs.Name("")
		for p, v := range now {
			if before[p] != v {
				found = p
				break
			}
		}
		for p := range before {
			if _, ok := now[p]; !ok && found == "" {
				found = p
			}
		}
		if before = now; found != "" {
			if err := send(found); err != nil {
				return err
			}
		}
	}
}

// results are folders that tasks write into.
var results = []safefs.Name{"coverage", "test-results", "playwright-report", "out", "tmp", "log", "logs", "storage"}

// Snapshot has the state of every source file of a folder, for finding out
// later what has changed. It also tells how long it took.
func Snapshot(ctx context.Context, root *safefs.Dir) (map[safefs.Name]string, time.Duration) {
	return files(ctx, root)
}

func files(ctx context.Context, root *safefs.Dir) (map[safefs.Name]string, time.Duration) {
	began := time.Now()
	out := map[safefs.Name]string{}
	queue := []safefs.Name{""}
	for len(queue) > 0 && len(out) < watchedMax && ctx.Err() == nil {
		rel := queue[0]
		queue = queue[1:]
		d, err := root.Walk(rel, nil)
		if err != nil {
			continue
		}
		_ = d.Each(func(e safefs.Entry) error {
			p := e.Name
			if rel != "" {
				p = rel.Join(e.Name)
			}
			switch {
			case e.Kind == safefs.Folder && !e.Name.Hidden() && !prj.Leave(e.Name) && !slices.Contains(results, e.Name):
				queue = append(queue, p)
			case e.Kind == safefs.File && !strings.HasPrefix(string(e.Name), safefs.TempPrefix) && !strings.HasSuffix(string(e.Name), ".log") && len(out) < watchedMax:
				if st, err := d.Lstat(e.Name); err == nil {
					out[p] = st.Version()
				}
			}
			return nil
		})
		d.Close()
	}
	return out, time.Since(began)
}
