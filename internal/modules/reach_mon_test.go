package modules

// How the actions of MON and ALR that decide themselves are tried (see rest in
// reach_test.go). Both modules also have tests of their own for this.
func init() {
	own := M{"name": "Too much", "condition": "above", "value": "project.mem:@project", "threshold": 1e9, "forSeconds": 300, "severity": "warning", "missing": "quiet", "first": "Look", "on": true}
	change := func(more M) M {
		out := M{"id": "@rule"}
		for k, v := range own {
			out[k] = v
		}
		for k, v := range more {
			out[k] = v
		}
		return out
	}
	quiet := M{"for": "project", "target": "@project", "minutes": 60, "repeat": "", "reason": "Work"}
	check := M{"name": "Shop", "kind": "web", "target": "https://shop.example.org/", "everySeconds": 300, "project": "@project", "from": "here"}
	for name, l := range map[string][]try{
		"alerts.choices":       look,
		"alerts.own.preview":   {{in: own, fails: "INVALID"}}, // as if the value did not exist
		"alerts.own.save":      {{in: own, fails: "INVALID"}, {in: change(nil), fails: "INVALID"}, {in: change(M{"value": "load"}), no: true}},
		"alerts.own.test":      deny(M{"id": "@rule"}),
		"alerts.own.remove":    deny(M{"id": "@rule"}),
		"alerts.own.versions":  deny(M{"id": "@rule"}),
		"alerts.own.restore":   deny(M{"id": "@rule", "version": 1}),
		"alerts.windows":       look,
		"alerts.window.set":    {{in: quiet, fails: "INVALID"}},
		"alerts.window.extend": deny(M{"id": "@window", "minutes": 30}),
		"alerts.window.end":    deny(M{"id": "@window"}),
		"mon.space.count":      mine("it counts only projects that the person may see; TestMON08_SpaceOfProjects in mon tries it with everything except one project"),
		"mon.use":              mine("a right on one project opens no measurements yet; TestMON08 in mon tries it with everything except one project"),
		"mon.changes":          mine("a right on one project opens no measurements yet; TestMON14 in mon tries it with everything except one project"),
		"mon.checks":           look,
		"mon.check.save":       {{in: check, fails: "INVALID"}, {in: M{"id": "@check", "name": "Shop", "kind": "web", "target": "https://shop.example.org/", "everySeconds": 300, "project": "%project", "from": "here"}, no: true}},
		"mon.check.try":        {{in: check, fails: "INVALID"}},
	} {
		rest[name] = l
	}
}
