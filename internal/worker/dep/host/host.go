package host

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/logline"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/release/hook"
)

// What can be asked.
const (
	Test          = "test"
	Checks        = "checks"
	Report        = "report"
	MessageAdd    = "message-add"
	MessageRemove = "message-remove"
)

// Results of checks.
const (
	None    = "none" // also shortly after a push, before the checks have begun
	Pending = "pending"
	Success = "success"
	Failure = "failure"
)

// own is the beginning of the names under which NOVA reports.
const own = "nova/"

// Do asks the host of the repository behind remote. A host of an unknown kind
// is no error: Kind is empty then.
//
//   - test: Name, and Can if the access is also enough for reports and
//     messages, as far as the host tells before something is written. Without
//     an error the repository can at least be read.
//   - checks: the combined result for Commit, without what NOVA has reported.
//   - report: shows State for Commit as nova/<Env>.
//   - message-add: lets the host send pushes and tags to Target, signed with
//     Secret, and returns the ID of this order. An earlier one is changed.
//   - message-remove: ends that, by ID or Target. Nothing left to end is fine.
func Do(ctx context.Context, remote string, in release.HostIn) (release.HostOut, error) {
	return std.do(ctx, remote, in)
}

func (c *client) do(ctx context.Context, remote string, in release.HostIn) (release.HostOut, error) {
	ctx, cancel := context.WithTimeout(ctx, wholeTime)
	defer cancel()
	var out release.HostOut
	if err := check(in); err != nil {
		return out, err
	}
	r, err := c.open(ctx, remote, in)
	if err != nil || r == nil {
		return out, err
	}
	out.Kind = r.kind
	switch in.Do {
	case Test:
		out.Name, out.Can, err = r.test(ctx)
	case Checks:
		out.Checks, err = r.checks(ctx, in.Commit)
		out.Can = err == nil
	case Report:
		err = r.report(ctx, in)
		out.Can = err == nil
	case MessageAdd:
		out.ID, err = r.add(ctx, in)
		out.Can = err == nil
	case MessageRemove:
		err = r.remove(ctx, in)
		out.Can = err == nil
	}
	return out, err
}

var (
	numberRule = regexp.MustCompile(`^[0-9]{1,19}$`)
	// ownRule is the form of the addresses at which NOVA takes messages.
	ownRule = regexp.MustCompile(`/(?:hook|\.well-known/nova-hook)/([a-z0-9]{8,40})$`)
)

func check(in release.HostIn) error {
	if in.ID != "" && !numberRule.MatchString(in.ID) {
		return fault.Invalid("id", "This is not a number of the host.")
	}
	switch in.Do {
	case Test:
		return nil
	case Checks, Report:
		if !release.Commit(in.Commit) {
			return fault.Invalid("commit", "This is not a commit.")
		}
		if in.Do == Checks {
			return nil
		}
		if !slices.Contains([]string{Pending, Success, Failure}, in.State) {
			return fault.Invalid("state", "Choose pending, success or failure.")
		}
		if !release.EnvRule.MatchString(in.Env) {
			return fault.Invalid("env", "This environment does not exist.")
		}
		if in.Target != "" && !link(in.Target, "https", "http") {
			return fault.Invalid("target", "This is not a web address.")
		}
		return nil
	case MessageAdd:
		if !link(in.Target, "https") || messageID(in.Target) == "" {
			return fault.Invalid("target", "Messages need an encrypted address of NOVA.")
		}
		if len(in.Secret) < hook.SecretMin || len(in.Secret) > 200 || strings.ContainsFunc(in.Secret, func(r rune) bool { return r <= ' ' || r >= 0x7f }) {
			return fault.Invalid("secret", "This secret does not fit.")
		}
		return nil
	case MessageRemove:
		if in.ID == "" && messageID(in.Target) == "" {
			return fault.Invalid("id", "Say which messages shall end.")
		}
		return nil
	}
	return fault.Invalid("do", "This cannot be asked.")
}

func link(s string, schemes ...string) bool {
	u, err := url.Parse(s)
	return err == nil && len(s) <= 255 && u.Host != "" && u.User == nil && slices.Contains(schemes, u.Scheme)
}

func messageID(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	if m := ownRule.FindStringSubmatch(u.Path); m != nil {
		return m[1]
	}
	return ""
}

func (r *repo) test(ctx context.Context) (name string, can bool, err error) {
	var p struct {
		Full string `json:"full_name"`           // GitHub, Gitea
		Path string `json:"path_with_namespace"` // GitLab
	}
	a, err := r.call(ctx, http.MethodGet, "", nil, &p)
	if err != nil {
		if is(err, noThing) { // hosts do not tell whether something private exists
			err = fault.Spec("GIT-01-E1").With("host", r.host)
		}
		return "", false, err
	}
	name = logline.Clean(p.Full + p.Path)
	if r.header.Get("Authorization") == "" {
		return name, false, nil
	}
	// Only who may order messages sees the list of them.
	if _, err := r.hooks(ctx); is(err, noRight) {
		return name, false, nil
	} else if err != nil {
		return "", false, err
	}
	switch r.kind {
	case hook.GitHub:
		// Tokens of the older kind name their rights with every answer.
		if s, ok := a.header["X-Oauth-Scopes"]; ok {
			return name, scopes(strings.Join(s, ",")), nil
		}
	case hook.GitLab:
		var t struct {
			Scopes []string `json:"scopes"`
		}
		if _, err := r.at(ctx, http.MethodGet, "/personal_access_tokens/self", nil, &t); err == nil && len(t.Scopes) > 0 {
			return name, slices.Contains(t.Scopes, "api"), nil
		}
	}
	return name, true, nil
}

// scopes tells whether an older token of GitHub may write reports and messages.
func scopes(s string) bool {
	has := map[string]bool{}
	for x := range strings.SplitSeq(s, ",") {
		has[strings.TrimSpace(x)] = true
	}
	return has["repo"] || has["public_repo"] || has["repo:status"] && (has["admin:repo_hook"] || has["write:repo_hook"])
}

// ---- Checks ------------------------------------------------------------------

// tally combines results. The worst one counts.
type tally struct{ failed, waits, passed bool }

func (t *tally) add(result string) {
	switch result {
	case Failure:
		t.failed = true
	case Pending:
		t.waits = true
	case Success:
		t.passed = true
	}
}

func (t *tally) result() string {
	switch {
	case t.failed:
		return Failure
	case t.waits:
		return Pending
	case t.passed:
		return Success
	}
	return None
}

func mine(name string) bool {
	return len(name) >= len(own) && strings.EqualFold(name[:len(own)], own)
}

func (r *repo) checks(ctx context.Context, commit string) (string, error) {
	var t tally
	var err error
	switch r.kind {
	case hook.GitHub:
		err = r.githubChecks(ctx, commit, &t)
	case hook.GitLab:
		err = r.gitlabChecks(ctx, commit, &t)
	case hook.Gitea:
		err = r.statuses(ctx, commit, "limit=50", &t)
	}
	switch {
	case is(err, noRight):
		return "", r.right("checks").WithDetail(detailOf(err))
	case is(err, noThing), is(err, "DEP-HOST-ANSWER") && strings.Contains(detailOf(err), "No commit found"):
		return "", r.unknown(err)
	case err != nil:
		return "", err
	}
	return t.result(), nil
}

func (r *repo) unknown(err error) error {
	return fault.New(404, "DEP-HOST-COMMIT", "“"+r.host+"” does not know this commit, or the access is not enough to see it.", "Send the commit to the host, and look at the rights of the token.").WithDetail(detailOf(err))
}

func detailOf(err error) string {
	var f *fault.Fault
	if errors.As(err, &f) {
		return f.Detail
	}
	return ""
}

func (r *repo) tooMany() error { return strange(r.host, "too many pages") }

// statuses reads the newest status of each name, at GitHub and Gitea.
func (r *repo) statuses(ctx context.Context, commit, size string, t *tally) error {
	seen := map[int64]bool{}
	for page := 1; page <= maxPages; page++ {
		var l struct {
			Statuses []struct {
				ID      int64  `json:"id"`
				Context string `json:"context"`
				State   string `json:"state"`  // GitHub
				Status  string `json:"status"` // Gitea
			} `json:"statuses"`
		}
		if _, err := r.call(ctx, http.MethodGet, "/commits/"+commit+"/status?"+size+"&page="+strconv.Itoa(page), nil, &l); err != nil {
			return err
		}
		fresh := false
		for _, s := range l.Statuses {
			if seen[s.ID] {
				continue
			}
			seen[s.ID], fresh = true, true
			if mine(s.Context) {
				continue
			}
			switch s.State + s.Status {
			case "success", "warning", "skipped":
				t.add(Success)
			case "error", "failure":
				t.add(Failure)
			default: // pending, running, and what is not known yet
				t.add(Pending)
			}
		}
		// Gitea may give smaller pages than it was asked for, so only a page
		// without anything new is the end.
		if !fresh {
			return nil
		}
	}
	return r.tooMany()
}

// ended judges a finished check of GitHub as its own rules for branches do.
func ended(status, conclusion string) string {
	switch {
	case status != "completed":
		return Pending
	case conclusion == "success", conclusion == "neutral", conclusion == "skipped":
		return Success
	}
	return Failure // failure, cancelled, timed_out, action_required, stale
}

func (r *repo) githubChecks(ctx context.Context, commit string, t *tally) error {
	if err := r.statuses(ctx, commit, "per_page=100", t); err != nil {
		return err
	}
	err := r.runs(ctx, commit, t)
	if is(err, noRight) {
		// Tokens with fine-grained rights cannot have the right for checks.
		// They can have the one for Actions, where most of them come from.
		err = r.actions(ctx, commit, t)
	}
	return err
}

func (r *repo) runs(ctx context.Context, commit string, t *tally) error {
	const size = 50
	for page := 1; page <= maxPages; page++ {
		var l struct {
			Runs []struct {
				Name       string `json:"name"`
				Status     string `json:"status"`
				Conclusion string `json:"conclusion"`
			} `json:"check_runs"`
		}
		if _, err := r.call(ctx, http.MethodGet, "/commits/"+commit+"/check-runs?filter=latest&per_page="+strconv.Itoa(size)+"&page="+strconv.Itoa(page), nil, &l); err != nil {
			return err
		}
		for _, c := range l.Runs {
			if !mine(c.Name) {
				t.add(ended(c.Status, c.Conclusion))
			}
		}
		if len(l.Runs) < size {
			return nil
		}
	}
	return r.tooMany()
}

func (r *repo) actions(ctx context.Context, commit string, t *tally) error {
	const size = 50
	type key struct {
		workflow int64
		event    string
	}
	seen := map[key]bool{}
	for page := 1; page <= maxPages; page++ {
		var l struct {
			Runs []struct {
				Workflow   int64  `json:"workflow_id"`
				Event      string `json:"event"`
				Status     string `json:"status"`
				Conclusion string `json:"conclusion"`
			} `json:"workflow_runs"`
		}
		if _, err := r.call(ctx, http.MethodGet, "/actions/runs?head_sha="+commit+"&per_page="+strconv.Itoa(size)+"&page="+strconv.Itoa(page), nil, &l); err != nil {
			return err
		}
		for _, c := range l.Runs {
			// The newest comes first and replaces the older ones.
			if k := (key{c.Workflow, c.Event}); !seen[k] {
				seen[k] = true
				t.add(ended(c.Status, c.Conclusion))
			}
		}
		if len(l.Runs) < size {
			return nil
		}
	}
	return r.tooMany()
}

func (r *repo) gitlabChecks(ctx context.Context, commit string, t *tally) error {
	const size = 100
	type status struct {
		ID    int64  `json:"id"`
		Name  string `json:"name"`
		Ref   string `json:"ref"`
		State string `json:"status"`
		May   bool   `json:"allow_failure"`
	}
	// A commit can have several pipelines. The newest job of a name counts.
	newest := map[[2]string]status{}
	for page := 1; ; page++ {
		if page > maxPages {
			return r.tooMany()
		}
		var l []status
		if _, err := r.call(ctx, http.MethodGet, "/repository/commits/"+commit+"/statuses?per_page="+strconv.Itoa(size)+"&page="+strconv.Itoa(page), nil, &l); err != nil {
			return err
		}
		for _, s := range l {
			k := [2]string{s.Ref, s.Name}
			if o, ok := newest[k]; !mine(s.Name) && (!ok || s.ID > o.ID) {
				newest[k] = s
			}
		}
		if len(l) < size {
			break
		}
	}
	for _, s := range newest {
		switch s.State {
		case "success", "skipped":
			t.add(Success)
		case "failed", "canceled":
			if s.May {
				t.add(Success)
			} else {
				t.add(Failure)
			}
		case "manual":
			if !s.May { // the pipeline stands until somebody presses the button
				t.add(Pending)
			}
		default: // created, pending, running, scheduled, ...
			t.add(Pending)
		}
	}
	return nil
}

// ---- Reports -------------------------------------------------------------------

func (r *repo) report(ctx context.Context, in release.HostIn) error {
	text := r.clean(in.Text)
	if l := []rune(text); len(l) > 140 { // the smallest limit of the three
		text = string(l[:139]) + "…"
	}
	body := map[string]string{"state": in.State, "context": own + in.Env}
	if text != "" {
		body["description"] = text
	}
	if in.Target != "" {
		body["target_url"] = in.Target
	}
	if r.kind == hook.GitLab && in.State == Failure {
		body["state"] = "failed"
	}
	a, err := r.call(ctx, http.MethodPost, "/statuses/"+in.Commit, body, nil)
	if a != nil && a.status == 409 && r.kind == hook.GitLab {
		// Somebody else changes a status of the same commit right now.
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
		a, err = r.call(ctx, http.MethodPost, "/statuses/"+in.Commit, body, nil)
	}
	switch {
	case err == nil:
		return nil
	case r.kind == hook.GitLab && a != nil && a.status == 400 && in.State == Pending && strings.Contains(a.says(), "Cannot transition status"):
		return nil // it is waiting or running already
	case is(err, noRight):
		return r.right("report").WithDetail(detailOf(err))
	case is(err, noThing), strings.Contains(detailOf(err), "No commit found"):
		return r.unknown(err)
	}
	return err
}

// ---- Messages ------------------------------------------------------------------

type order struct {
	ID     int64  `json:"id"`
	URL    string `json:"url"` // GitLab; at GitHub the address of the order itself
	Config struct {
		URL string `json:"url"`
	} `json:"config"`
}

func (r *repo) target(o order) string {
	if r.kind == hook.GitLab {
		return o.URL
	}
	return o.Config.URL
}

func (r *repo) hooks(ctx context.Context) ([]order, error) {
	var all []order
	seen := map[int64]bool{}
	size := "per_page=100"
	if r.kind == hook.Gitea {
		size = "limit=50"
	}
	for page := 1; page <= maxPages; page++ {
		var l []order
		if _, err := r.call(ctx, http.MethodGet, "/hooks?"+size+"&page="+strconv.Itoa(page), nil, &l); err != nil {
			return nil, r.noMessages(err)
		}
		fresh := false
		for _, o := range l {
			if !seen[o.ID] {
				seen[o.ID], fresh = true, true
				all = append(all, o)
			}
		}
		if !fresh {
			return all, nil
		}
	}
	return nil, r.tooMany()
}

// noMessages: hosts hide the orders from everybody who may not change them.
func (r *repo) noMessages(err error) error {
	if is(err, noRight, noThing) {
		return r.right("message").WithDetail(detailOf(err))
	}
	return err
}

// ours finds the orders for the same message address, whatever the name of the
// server was then. A number counts only if the order looks like one of NOVA,
// because it may come from another host.
func (r *repo) ours(ctx context.Context, in release.HostIn) ([]order, error) {
	l, err := r.hooks(ctx)
	if err != nil {
		return nil, err
	}
	want := messageID(in.Target)
	return slices.DeleteFunc(l, func(o order) bool {
		id := messageID(r.target(o))
		return id == "" || id != want && strconv.FormatInt(o.ID, 10) != in.ID
	}), nil
}

func (r *repo) add(ctx context.Context, in release.HostIn) (string, error) {
	old, err := r.ours(ctx, in)
	if err != nil {
		return "", err
	}
	config := map[string]string{"url": in.Target, "content_type": "json", "secret": in.Secret}
	body := map[string]any{"active": true, "events": []string{"push"}, "config": config} // "push" includes tags
	change := http.MethodPatch
	switch r.kind {
	case hook.GitHub:
		config["insecure_ssl"] = "0"
		if len(old) == 0 {
			body["name"] = "web"
		}
	case hook.Gitea:
		if len(old) == 0 {
			body["type"] = "gitea"
		}
	case hook.GitLab:
		change = http.MethodPut
		body = map[string]any{"url": in.Target, "token": in.Secret, "push_events": true, "tag_push_events": true, "enable_ssl_verification": true}
	}
	var made order
	if len(old) == 0 {
		_, err = r.call(ctx, http.MethodPost, "/hooks", body, &made)
	} else {
		_, err = r.call(ctx, change, "/hooks/"+strconv.FormatInt(old[0].ID, 10), body, &made)
	}
	if err != nil {
		if d := strings.ToLower(detailOf(err)); is(err, "DEP-HOST-ANSWER") && (strings.Contains(d, "reachable") || strings.Contains(d, "blocked") || strings.Contains(d, "invalid url")) {
			return "", fault.Spec("DEP-03-E1").WithDetail(detailOf(err))
		}
		return "", r.noMessages(err)
	}
	if made.ID == 0 {
		return "", strange(r.host, "no number")
	}
	for _, o := range old[min(1, len(old)):] {
		if err := r.end(ctx, o.ID); err != nil {
			return "", err
		}
	}
	return strconv.FormatInt(made.ID, 10), nil
}

func (r *repo) end(ctx context.Context, id int64) error {
	_, err := r.call(ctx, http.MethodDelete, "/hooks/"+strconv.FormatInt(id, 10), nil, nil)
	if is(err, noThing) {
		return nil // somebody was quicker
	}
	return r.noMessages(err)
}

func (r *repo) remove(ctx context.Context, in release.HostIn) error {
	l, err := r.ours(ctx, in)
	if err != nil {
		return err
	}
	for _, o := range l {
		if err := r.end(ctx, o.ID); err != nil {
			return err
		}
	}
	return nil
}
