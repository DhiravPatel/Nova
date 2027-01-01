package modules

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/catalog"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/modules/alr"
)

// TestALR04_EveryStepExists: an alert offers only what opens a real place or
// runs a real action (ALR-04). The places live in the interface, so its
// sources are read.
func TestALR04_EveryStepExists(t *testing.T) {
	k := coretest.New(t, Register)
	actions, inputs := map[string]core.Action{}, k.Inputs()
	for _, a := range k.Actions() {
		actions[a.Name] = a
	}
	source := map[string]string{}
	read := func(app string) string {
		if s, ok := source[app]; ok {
			return s
		}
		var b strings.Builder
		files, _ := filepath.Glob("../../web/src/apps/" + app + "/*.ts*")
		for _, f := range files {
			if strings.Contains(f, ".test.") || strings.HasSuffix(f, "mock.ts") {
				continue
			}
			x, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			b.Write(x)
		}
		source[app] = b.String()
		return source[app]
	}
	for rule, l := range alr.EveryStep() {
		if len(l) == 0 {
			t.Errorf("%s offers no step at all", rule)
		}
		for _, s := range l {
			if s.Action != "" {
				a, ok := actions[s.Action]
				if !ok {
					t.Errorf("%s %s: there is no action %s", rule, s.ID, s.Action)
					continue
				}
				for f := range s.Input {
					if _, ok := fieldOf(inputs[s.Action], f); !ok {
						t.Errorf("%s %s: %s has no field %q", rule, s.ID, s.Action, f)
					}
				}
				if a.Risk >= core.Disrupt && s.Effect == "" {
					t.Errorf("%s %s does not say what it does to others", rule, s.ID)
				}
				continue
			}
			if _, ok := catalog.Permissions[s.Needs()]; !ok {
				t.Errorf("%s %s: there is no permission %q", rule, s.ID, s.Needs())
			}
			text := read(s.App)
			if text == "" {
				t.Errorf("%s %s: there is no application %s", rule, s.ID, s.App)
				continue
			}
			for name, v := range s.Params {
				if ok, _ := regexp.MatchString(`\bparams\.`+name+`\b|\b`+name+`\??:|\{[^}\n]*\b`+name+`\b[^}\n]*\} = `, text); !ok {
					t.Errorf("%s %s: %s does not know %q", rule, s.ID, s.App, name)
				}
				if word, ok := v.(string); ok && (name == "tab" || name == "sort" || name == "group") && !strings.Contains(text, "'"+word+"'") && !strings.Contains(text, `"`+word+`"`) {
					t.Errorf("%s %s: %s has no %s %q", rule, s.ID, s.App, name, word)
				}
			}
		}
	}
}
