package dep

import "context"

// forGit is offered as "git.released": the history marks commits that were
// released (GIT-09).
type forGit struct{ m *Module }

// Released names the commits of a project that became a release: "live" while
// one of them serves somewhere, "released" for the others.
func (f forGit) Released(project string) map[string]string {
	out := map[string]string{}
	for _, id := range f.m.appsOf(project) {
		a := f.m.get(id)
		if a == nil {
			continue
		}
		l, err := f.m.releases(context.Background(), `WHERE app=? AND commit_id<>'' AND state='stored' ORDER BY created_at DESC LIMIT 500`, id)
		if err != nil {
			f.m.k.Log.Warn("the releases of an application cannot be read", "err", err)
			continue
		}
		live := map[string]bool{}
		for _, e := range a.Envs {
			if p := f.m.place(id, e.Name, "live"); p != nil {
				live[p.Release] = true
			}
		}
		for _, r := range l {
			if live[r.ID] {
				out[r.Commit] = "live"
			} else if out[r.Commit] == "" {
				out[r.Commit] = "released"
			}
		}
	}
	return out
}
