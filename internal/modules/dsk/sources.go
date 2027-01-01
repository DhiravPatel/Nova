package dsk

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/catalog"
	"github.com/nova-desktop/nova/internal/core"
)

// jobEnded tells a person about the end of a long job of their own, and about
// every one that failed.
func (d *Desk) jobEnded(j core.JobInfo) {
	if j.Person == "" || j.State == "stopped" {
		return // whoever stopped it knows
	}
	took := core.ParseTime(j.EndedAt).Sub(core.ParseTime(j.StartedAt))
	n := Note{Cause: "job:" + j.ID, Kind: KindJob, Module: catalog.Features[j.Feature].Module, Object: core.Object{Kind: "job", ID: j.ID, Name: j.Title}, Severity: Success, Title: j.Title + ": finished."}
	if j.State != "succeeded" {
		n.Severity, n.Title = Error, j.Title+": this did not succeed."
		if j.Error != nil {
			n.Body = strings.TrimSpace(j.Error.Message + " " + j.Error.Next)
		}
	} else if took < longJob {
		return
	}
	if n.Module == "" && len(j.Feature) >= 3 {
		n.Module = j.Feature[:3]
	}
	if err := d.Tell(context.Background(), j.Person, n); err != nil {
		d.k.Log.Warn("end of a job was not told", "job", j.ID, "err", err)
	}
}

// news turns an event into a message. The texts name what happened and to
// whom; the event itself decides who sees it.
var news = map[string]func(e core.Event) Note{
	"identity.recovery-used": func(e core.Event) Note {
		return Note{Severity: Warning, Title: "A recovery code of " + e.Object.Name + " was used.", Body: "If that was not expected, change the password and end all sessions."}
	},
	"identity.factor-changed": func(e core.Event) Note {
		return Note{Severity: Info, Title: "The ways to sign in of " + e.Object.Name + " were changed.", Body: "If that was not expected, look at the security page of the account."}
	},
	"identity.password-changed": func(e core.Event) Note {
		return Note{Severity: Info, Title: "The password of " + e.Object.Name + " was changed."}
	},
	"identity.reset": func(e core.Event) Note {
		return Note{Severity: Warning, Title: "The access of " + e.Object.Name + " was set anew on the console of the server."}
	},
	"person.role-changed": func(e core.Event) Note {
		by, _ := e.Data["by"].(string)
		if by == "" {
			by = "NOVA"
		}
		// The person reads who did it (PRM-R6).
		if e.Person != "" {
			return Note{Severity: Info, Title: by + " changed your access.", Body: "People shows what you may do now."}
		}
		return Note{Severity: Info, Title: by + " changed the access of " + e.Object.Name + "."}
	},
	"update.nova-available": func(e core.Event) Note {
		v, _ := e.Data["version"].(string)
		return Note{Severity: Info, Title: strings.TrimSpace("A new version of NOVA is available. " + v), Need: "server.update"}
	},
	"nova.updated": func(e core.Event) Note {
		return Note{Severity: Success, Title: "NOVA was updated.", Need: "server.update"}
	},
}

// needs of events that are not limited to one person.
var newsNeed = map[string]string{"IAM": "people.manage", "PRM": "people.manage"}

func (d *Desk) listen() {
	for name, make := range news {
		d.k.On(name, func(ctx context.Context, e core.Event) {
			n := make(e)
			n.Kind, n.Module, n.Object, n.Event = KindNews, e.Module, e.Object, e.ID
			n.Cause = fmt.Sprintf("%s:%s:%s", e.Name, e.Object.ID, core.ParseTime(e.At).Truncate(24*time.Hour).Format(time.DateOnly))
			var err error
			if e.Person != "" {
				n.Need = ""
				err = d.Tell(ctx, e.Person, n)
			} else {
				if n.Need == "" {
					n.Need = newsNeed[e.Module]
				}
				err = d.TellAll(ctx, n)
			}
			if err != nil && ctx.Err() == nil {
				d.k.Log.Warn("event was not told", "event", e.Name, "err", err)
			}
		})
	}
}
