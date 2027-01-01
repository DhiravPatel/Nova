package api

import "github.com/nova-desktop/nova/internal/fault"

// Labels of what belongs to a release. Whoever starts an image by hand gets its
// labels too, so they count only together with the name that NOVA gives.
const (
	LabelApp     = "app.nova.app"
	LabelEnv     = "app.nova.env"
	LabelRelease = "app.nova.release"
	LabelPort    = "app.nova.port"
	LabelPath    = "app.nova.path" // of a kept folder, on its volume
	// LabelHidden names the variables that came from Secrets, never values.
	LabelHidden = "app.nova.hidden"
)

// Release names the release to which a container belongs.
type Release struct {
	App     string `json:"app"`
	Env     string `json:"env"`
	Release string `json:"release"`
}

// OfRelease refuses to change a container behind the back of the Deployment
// Center.
func OfRelease(r *Release) error {
	return fault.New(409, "CTR-RELEASE", "This container belongs to a release.", "Start, stop or change it in the Deployment Center, which leads visitors as well.").With("app", r.App).With("env", r.Env).With("release", r.Release)
}
