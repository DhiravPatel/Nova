package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
)

var jobSteps = []string{`
CREATE TABLE jobs (
  id TEXT PRIMARY KEY, person TEXT NOT NULL, kind TEXT NOT NULL,
  state TEXT NOT NULL CHECK (state IN ('waiting','running','stopping','succeeded','failed','stopped','interrupted')),
  started_at TEXT NOT NULL, ended_at TEXT NOT NULL, info TEXT NOT NULL, params TEXT NOT NULL
) STRICT;
CREATE INDEX jobs_started ON jobs(started_at);
CREATE TABLE job_log (job TEXT NOT NULL REFERENCES jobs(id) ON DELETE CASCADE, n INTEGER NOT NULL, at TEXT NOT NULL, line TEXT NOT NULL, PRIMARY KEY (job, n)) STRICT, WITHOUT ROWID;
`}

const (
	jobLife    = 14 * 24 * time.Hour
	jobLogMax  = 5000
	jobLineMax = 2000
)

type JobInfo struct {
	ID         string          `json:"id"`
	Kind       string          `json:"kind"`
	Title      string          `json:"title"`
	Feature    string          `json:"feature"`
	Object     Object          `json:"object"`
	State      string          `json:"state"`
	Step       string          `json:"step"`
	Done       int64           `json:"done"`
	Total      int64           `json:"total"` // 0 if unknown
	Unit       string          `json:"unit"`  // bytes, files, steps
	StartedAt  string          `json:"startedAt"`
	EndedAt    string          `json:"endedAt,omitempty"`
	Error      *fault.Fault    `json:"error,omitempty"`
	Result     json.RawMessage `json:"result,omitempty"`
	CanStop    bool            `json:"canStop"`
	StopEffect string          `json:"stopEffect"` // what happens when it is stopped
	Person     string          `json:"person"`
	// Program is the access token that began it, if it was not a person.
	Program string `json:"program,omitempty"`
}

type JobSpec struct {
	Kind       string // for example files.copy
	Title      string // a sentence for people
	Object     Object
	CanStop    bool
	StopEffect string
	// Locks name objects that no other job may use now, such as project:ID.
	Locks []string
	// Heavy jobs run one at a time on small machines.
	Heavy bool
	// Params let a job be continued after a restart; see Resumable.
	Params any
}

// Job is a running job as its own code sees it. Use j.Ctx for calls.
type Job struct {
	*Ctx
	Params json.RawMessage
	js     *Jobs

	mu     sync.Mutex
	info   JobInfo
	logN   int
	saved  time.Time
	cancel context.CancelFunc
}

type Jobs struct {
	k *Kernel

	mu       sync.Mutex
	running  map[string]*Job
	locks    map[string]string // lock -> title of the job
	heavy    chan struct{}
	resume   map[string]func(*Job) (any, error)
	watchers map[chan JobInfo]struct{}
	onEnd    []func(JobInfo)
}

func newJobs(k *Kernel) *Jobs {
	return &Jobs{k: k, running: map[string]*Job{}, locks: map[string]string{}, heavy: make(chan struct{}, max(1, runtime.NumCPU()/2)),
		resume: map[string]func(*Job) (any, error){}, watchers: map[chan JobInfo]struct{}{}}
}

// Resumable names the code that continues jobs of a kind after a restart. It
// must begin from a safe point by itself. Other kinds are reported as
// interrupted.
func (js *Jobs) Resumable(kind string, fn func(*Job) (any, error)) { js.resume[kind] = fn }

// OnEnd calls fn once for every job that is over, also for those that a
// restart has interrupted. Used by the notifications (DSK-07).
func (js *Jobs) OnEnd(fn func(JobInfo)) { js.onEnd = append(js.onEnd, fn) }

func (js *Jobs) ended(i JobInfo) {
	for _, fn := range js.onEnd {
		fn(i)
	}
}

// Start creates a job and returns at once. The job belongs to the server and
// goes on when the browser leaves.
func (js *Jobs) Start(c *Ctx, spec JobSpec, fn func(*Job) (any, error)) (JobInfo, error) {
	params, err := json.Marshal(spec.Params)
	if err != nil {
		return JobInfo{}, err
	}
	person := ""
	if c.Person != nil {
		person = c.Person.ID
	}
	info := JobInfo{ID: NewID(), Kind: spec.Kind, Title: spec.Title, Feature: c.Action.Feature, Object: spec.Object, State: "waiting",
		StartedAt: Now(), CanStop: spec.CanStop, StopEffect: spec.StopEffect, Person: person}
	if c.Person != nil && c.Person.Program != nil {
		info.Program = c.Person.Program.ID
	}
	j := &Job{Params: params, js: js, info: info}
	return info, js.launch(c, j, spec, fn, true)
}

func (js *Jobs) launch(c *Ctx, j *Job, spec JobSpec, fn func(*Job) (any, error), fresh bool) error {
	ctx, cancel := context.WithCancel(js.k.ctx)
	j.cancel = cancel
	j.Ctx = &Ctx{Context: ctx, K: js.k, Person: c.Person.begun(time.Now()), Meta: c.Meta, Action: c.Action, Target: spec.Object, auditID: c.auditID, begun: time.Now()}

	js.mu.Lock()
	for _, l := range spec.Locks {
		if t, taken := js.locks[l]; taken {
			js.mu.Unlock()
			cancel()
			return fault.New(409, "BUSY", "Something else is working on this right now: "+t+".", "Wait until it is finished, or stop it in the list of jobs.").With("job", t)
		}
	}
	for _, l := range spec.Locks {
		js.locks[l] = spec.Title
	}
	js.running[j.info.ID] = j
	js.mu.Unlock()
	unlock := sync.OnceFunc(func() {
		js.mu.Lock()
		defer js.mu.Unlock()
		for _, l := range spec.Locks {
			delete(js.locks, l)
		}
	})
	release := func() {
		unlock()
		js.mu.Lock()
		delete(js.running, j.info.ID)
		js.mu.Unlock()
		cancel()
	}
	if fresh {
		b, _ := json.Marshal(j.info)
		if _, err := js.k.Volatile.Exec(c, `INSERT INTO jobs (id,person,kind,state,started_at,ended_at,info,params) VALUES (?,?,?,?,?,'',?,?)`,
			j.info.ID, j.info.Person, j.info.Kind, j.info.State, j.info.StartedAt, string(b), string(j.Params)); err != nil {
			release()
			return err
		}
	}
	js.tell(j.info)
	js.k.wg.Go(func() {
		defer release()
		js.k.waitReady() // jobs of the last run continue only then
		if spec.Heavy {
			select {
			case js.heavy <- struct{}{}:
				defer func() { <-js.heavy }()
			case <-ctx.Done():
				unlock()
				j.end(nil, ctx.Err())
				return
			}
		}
		j.update(func(i *JobInfo) {
			if i.State != "stopping" { // a stop may be faster than the start
				i.State = "running"
			}
		}, true)
		res, err := func() (res any, err error) {
			defer func() {
				if v := recover(); v != nil {
					js.k.Log.Error("job failed unexpectedly", "kind", spec.Kind, "panic", v)
					err = fmt.Errorf("unexpected failure in %s", spec.Kind)
				}
			}()
			return fn(j)
		}()
		unlock() // before anybody can see that it is over and begins the next one
		j.end(res, err)
	})
	return nil
}

func (j *Job) update(fn func(*JobInfo), save bool) {
	j.mu.Lock()
	fn(&j.info)
	info := j.info
	if save = save || time.Since(j.saved) > 2*time.Second; save {
		j.saved = time.Now()
	}
	if save {
		b, _ := json.Marshal(info)
		if _, err := j.js.k.Volatile.Exec(context.WithoutCancel(j.Ctx), `UPDATE jobs SET state=?, ended_at=?, info=? WHERE id=?`, info.State, info.EndedAt, string(b), info.ID); err != nil {
			j.js.k.Log.Error("job could not be stored", "job", info.ID, "err", err)
		}
	}
	j.mu.Unlock()
	j.js.tell(info)
}

func (j *Job) Info() JobInfo { j.mu.Lock(); defer j.mu.Unlock(); return j.info }

// Step says in words what is happening now.
func (j *Job) Step(s string) { j.update(func(i *JobInfo) { i.Step = s }, false) }

// Progress never moves backwards. total 0 means unknown.
func (j *Job) Progress(done, total int64, unit string) {
	j.update(func(i *JobInfo) { i.Done, i.Total, i.Unit = max(done, i.Done), total, unit }, false)
}

// Logf adds a line to the log of the job. Secrets do not belong here.
func (j *Job) Logf(format string, a ...any) {
	line := fmt.Sprintf(format, a...)
	if len(line) > jobLineMax {
		line = line[:jobLineMax]
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.logN >= jobLogMax {
		return
	}
	j.logN++
	_, _ = j.js.k.Volatile.Exec(context.WithoutCancel(j.Ctx), `INSERT OR IGNORE INTO job_log VALUES (?,(SELECT coalesce(max(n),0)+1 FROM job_log WHERE job=?),?,?)`, j.info.ID, j.info.ID, Now(), line)
}

func (j *Job) end(res any, err error) {
	if err != nil && j.js.k.ctx.Err() != nil {
		return // Core is ending; the next start decides about this job.
	}
	err = ended(j.Ctx, err)
	stopped := j.Info().State == "stopping" && (errors.Is(err, context.Canceled) || fault.From(err) != nil && fault.From(err).Code == "STOPPED")
	b, merr := json.Marshal(res)
	if err == nil {
		err = merr
	}
	j.update(func(i *JobInfo) {
		i.EndedAt = Now()
		if res != nil && merr == nil {
			i.Result = b // also what a stopped or failed job has done
		}
		switch {
		case stopped:
			i.State = "stopped"
		case err != nil:
			i.State, i.Error = "failed", fault.From(err)
		default:
			i.State, i.Result = "succeeded", b
		}
	}, true)
	j.js.ended(j.Info())
}

func (js *Jobs) tell(i JobInfo) {
	js.mu.Lock()
	defer js.mu.Unlock()
	for w := range js.watchers {
		select {
		case w <- i:
		default: // the browser is slow; the next change or the list corrects it
		}
	}
}

func (js *Jobs) visible(c *Ctx, i JobInfo) bool {
	if c.Person != nil && c.Person.Program != nil {
		return i.Program == c.Person.Program.ID // a token follows what it began
	}
	return c.Person != nil && (i.Person == c.Person.ID || c.MayAll("audit.read"))
}

func (js *Jobs) List(ctx context.Context, tail string, args ...any) ([]JobInfo, error) {
	rows, err := js.k.Volatile.Read().QueryContext(ctx, `SELECT info FROM jobs `+tail, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []JobInfo{}
	for rows.Next() {
		var s string
		var i JobInfo
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(s), &i); err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

func (js *Jobs) Get(ctx context.Context, id string) (JobInfo, error) {
	js.mu.Lock()
	j := js.running[id]
	js.mu.Unlock()
	if j != nil {
		return j.Info(), nil
	}
	l, err := js.List(ctx, `WHERE id=?`, id)
	if err != nil {
		return JobInfo{}, err
	}
	if len(l) == 0 {
		return JobInfo{}, fault.NotFound()
	}
	return l[0], nil
}

func (js *Jobs) Stop(id string) error {
	js.mu.Lock()
	j := js.running[id]
	js.mu.Unlock()
	if j == nil {
		return fault.New(409, "JOB-OVER", "This job is already finished.", "Look at its result.")
	}
	if !j.Info().CanStop {
		return fault.New(409, "JOB-FIXED", "This job cannot be stopped safely now.", "Wait until it is finished.")
	}
	j.update(func(i *JobInfo) { i.State = "stopping" }, true)
	j.cancel()
	return nil
}

// recover decides about jobs that a restart has interrupted.
func (js *Jobs) recover(ctx context.Context) error {
	rows, err := js.k.Volatile.Read().QueryContext(ctx, `SELECT info, params FROM jobs WHERE ended_at = ''`)
	if err != nil {
		return err
	}
	type open struct {
		i JobInfo
		p string
	}
	var list []open
	for rows.Next() {
		var s string
		var o open
		if err := rows.Scan(&s, &o.p); err != nil {
			rows.Close()
			return err
		}
		if err := json.Unmarshal([]byte(s), &o.i); err != nil {
			rows.Close()
			return err
		}
		list = append(list, o)
	}
	if err := joinErr(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, o := range list {
		j := &Job{Params: json.RawMessage(o.p), js: js, info: o.i}
		fn := js.resume[o.i.Kind]
		c := js.k.System(ctx, o.i.Kind, o.i.Feature)
		var perr error
		if o.i.Person != "" {
			var pc *Ctx
			if pc, perr = js.k.ForPerson(ctx, o.i.Person, o.i.Kind, o.i.Feature); perr == nil {
				c = pc
			}
		}
		if fn != nil && perr == nil && o.i.State != "stopping" {
			if js.launch(c, j, JobSpec{Kind: o.i.Kind, Title: o.i.Title, Object: o.i.Object, CanStop: o.i.CanStop}, fn, false) == nil {
				continue
			}
		}
		j.Ctx = c
		j.update(func(i *JobInfo) {
			i.State, i.EndedAt = "interrupted", Now()
			i.Error = fault.New(409, "JOB-INTERRUPTED", "NOVA was restarted while this was running.", "Look at the present state and start it again if needed.")
		}, true)
		js.ended(j.Info())
	}
	return nil
}

func (js *Jobs) clean(ctx context.Context) error {
	_, err := js.k.Volatile.Exec(ctx, `DELETE FROM jobs WHERE ended_at <> '' AND ended_at < ?`, FormatTime(time.Now().Add(-jobLife)))
	return err
}

type idIn struct {
	ID string `json:"id"`
}

type JobDetail struct {
	JobInfo
	Log []string `json:"log"`
}

func (js *Jobs) register(k *Kernel) {
	Handle(k, Action{Name: "jobs.list", Feature: "DSK-08", Permission: SignedIn, Risk: View, Programs: Yes}, func(c *Ctx, _ struct{}) ([]JobInfo, error) {
		tail, args := `WHERE person=? ORDER BY started_at DESC LIMIT 200`, []any{c.Person.ID}
		if c.MayAll("audit.read") {
			tail, args = `ORDER BY started_at DESC LIMIT 200`, nil
		}
		l, err := js.List(c, tail, args...)
		if c.Person.Program != nil {
			l = slices.DeleteFunc(l, func(i JobInfo) bool { return !js.visible(c, i) })
		}
		return l, err
	})
	Handle(k, Action{Name: "jobs.get", Feature: "DSK-08", Permission: SignedIn, Risk: View, Programs: Yes}, func(c *Ctx, in idIn) (d JobDetail, err error) {
		if d.JobInfo, err = js.Get(c, in.ID); err != nil {
			return d, err
		}
		if !js.visible(c, d.JobInfo) {
			return JobDetail{}, fault.NotFound()
		}
		rows, err := k.Volatile.Read().QueryContext(c, `SELECT line FROM job_log WHERE job=? ORDER BY n`, in.ID)
		if err != nil {
			return d, err
		}
		defer rows.Close()
		d.Log = []string{}
		for rows.Next() {
			var l string
			if err := rows.Scan(&l); err != nil {
				return d, err
			}
			d.Log = append(d.Log, l)
		}
		return d, rows.Err()
	})
	Handle(k, Action{Name: "jobs.stop", Feature: "DSK-08", Permission: SignedIn, Risk: Change, Programs: Yes}, func(c *Ctx, in idIn) (struct{}, error) {
		i, err := js.Get(c, in.ID)
		if err != nil || !js.visible(c, i) {
			return struct{}{}, fault.NotFound()
		}
		c.Note("job", i.Title)
		return struct{}{}, js.Stop(in.ID)
	})
	Stream(k, Action{Name: "jobs", Feature: "DSK-08", Permission: SignedIn, Risk: View}, func(c *Ctx, _ struct{}, s *rpc.Stream) error {
		ch := make(chan JobInfo, 64)
		js.mu.Lock()
		js.watchers[ch] = struct{}{}
		js.mu.Unlock()
		defer func() { js.mu.Lock(); delete(js.watchers, ch); js.mu.Unlock() }()
		for {
			select {
			case <-c.Done():
				return c.Err()
			case i := <-ch:
				if js.visible(c, i) {
					if err := s.Send(i); err != nil {
						return err
					}
				}
			}
		}
	})
}
