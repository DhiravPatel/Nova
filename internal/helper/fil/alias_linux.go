package fil

import (
	"os"
	"strconv"
	"strings"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// otherNames lists the names that other mounts give to a file of an opened
// folder. If the system does not tell, the answer is an error and not "none".
func otherNames(d *safefs.Dir, p string) ([]string, error) {
	unsure := func(err error) error {
		f := fault.New(503, "FIL-PLACE-UNKNOWN", "NOVA cannot find out where this file really is, so it is left alone.", "Try again.")
		if err != nil {
			return f.WithDetail(err.Error())
		}
		return f
	}
	about, err := os.ReadFile("/proc/self/fdinfo/" + strconv.Itoa(d.FD()))
	if err != nil {
		return nil, unsure(err)
	}
	id := ""
	for l := range strings.Lines(string(about)) {
		if v, ok := strings.CutPrefix(l, "mnt_id:"); ok {
			id = strings.TrimSpace(v)
		}
	}
	list, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil, unsure(err)
	}
	l, ok := aliases(string(list), id, p)
	if !ok {
		return nil, unsure(nil)
	}
	return l, nil
}
