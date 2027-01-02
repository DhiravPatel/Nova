package modules

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
)

// Whoever confirms an action confirms the name of its target. So every input
// names one, also if a value in it is unknown, and no input makes the kernel
// stop before it could refuse it.
func TestEveryTargetHasAName(t *testing.T) {
	k := coretest.New(t, Register)
	inputs := k.Inputs()
	for _, a := range k.Actions() {
		filled, _ := k.PlantInput(a.Name)
		for _, in := range []json.RawMessage{json.RawMessage(`{}`), filled} {
			v := reflect.New(inputs[a.Name])
			if err := json.Unmarshal(in, v.Interface()); err != nil {
				continue // refused before its target is asked for
			}
			named, ok := v.Interface().(core.Targeted)
			if !ok {
				continue // the kernel stops tests of such an action, if it needs a name
			}
			o, stopped := object(named)
			if stopped != nil {
				t.Errorf("%s: the target of %s: %v", a.Name, in, stopped)
			} else if string(in) != `{}` && a.Risk >= core.Disrupt && !a.NoConfirm && o.Name == "" {
				t.Errorf("%s names nothing for %s", a.Name, in)
			}
		}
	}
}

func object(x core.Targeted) (o core.Object, stopped any) {
	defer func() { stopped = recover() }()
	return x.Object(), nil
}
