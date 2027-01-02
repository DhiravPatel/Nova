package ins

import "slices"

// OwnHosts are the names and numbers of all ways to NOVA that are open or may
// open again. Foreign code must never get one of them (PRV-R1).
func (m *Module) OwnHosts() (out []string) {
	for _, x := range m.roads.list() {
		if x.State == closed || x.State == failed {
			continue
		}
		for _, h := range x.Hosts {
			if !slices.Contains(out, h) {
				out = append(out, h)
			}
		}
	}
	return out
}
