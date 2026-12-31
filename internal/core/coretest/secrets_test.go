package coretest_test

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
)

type in struct {
	Name     string `json:"name"`
	Password string `json:"password"`
	Where    string `json:"where"`
}

// The search itself has to find a value in every place, otherwise a green
// test would prove nothing.
func TestSearchFindsPlantedSecrets(t *testing.T) {
	for where, want := range map[string]string{"nowhere": "", "audit": "", "event": "events of events", "fault": "fault of", "log": "log of the program", "history": "settings_history", "encoded": "base64", "job": "job_log"} {
		k := coretest.New(t, func(k *core.Kernel) error {
			core.Handle(k, core.Action{Name: "t.do", Feature: "FIL-08"}, func(c *core.Ctx, i in) (struct{}, error) {
				switch i.Where {
				case "audit":
					c.Note("password", i.Password) // the net of the kernel covers it
				case "event":
					c.Emit("file.trashed", core.Data{"x": i.Password})
				case "fault":
					return struct{}{}, fault.New(400, "X", "Wrong: "+i.Password, "")
				case "log":
					k.Log.Info("hello", "p", i.Password)
				case "history":
					_, err := k.Settings.Set(c, "", "", "iam.never-block", i.Password)
					return struct{}{}, err
				case "encoded":
					k.Log.Info("header", "v", base64.StdEncoding.EncodeToString([]byte("robin:"+i.Password)))
				case "job":
					_, err := k.Jobs.Start(c, core.JobSpec{Kind: "t", Title: "t"}, func(j *core.Job) (any, error) { j.Logf("%s", i.Password); return nil, nil })
					return struct{}{}, err
				}
				return struct{}{}, nil
			})
			return k.Setting(core.SettingDef{Key: "iam.never-block", Kind: core.Text, Default: "", Max: 200, Name: "x", Module: "IAM"})
		})
		_, _ = k.As("Owner").Try("t.do", in{"x", k.Plant("password"), where}, "")
		if where == "job" {
			k.WaitJob(jobID(t, k))
		}
		got := strings.Join(k.Leaks(), "\n")
		if (want == "") != (got == "") || !strings.Contains(got, want) {
			t.Errorf("%s: wanted %q, found:\n%s", where, want, got)
		}
	}
}

func jobID(t *testing.T, k *coretest.Kit) string {
	l, err := k.Jobs.List(t.Context(), "")
	if err != nil || len(l) != 1 {
		t.Fatal(len(l), err)
	}
	return l[0].ID
}

type base struct {
	ID    string `json:"id"`
	Token string `json:"token"`
}

type embeds struct {
	base
	Name string `json:"name"`
}

func TestPlantInput(t *testing.T) {
	k := coretest.New(t, func(k *core.Kernel) error {
		core.Handle(k, core.Action{Name: "t.do", Feature: "FIL-08"}, func(*core.Ctx, in) (struct{}, error) { return struct{}{}, nil })
		core.Handle(k, core.Action{Name: "t.embeds", Feature: "FIL-08"}, func(*core.Ctx, embeds) (struct{}, error) { return struct{}{}, nil })
		return nil
	})
	if b, n := k.PlantInput("t.do"); n != 1 || !strings.Contains(string(b), `"password":"Plant-`) || !strings.Contains(string(b), `"name":"x"`) {
		t.Fatal(string(b), n)
	}
	if b, n := k.PlantInput("t.embeds"); n != 1 || !strings.Contains(string(b), `"token":"Plant-`) || !strings.Contains(string(b), `"id":"x"`) {
		t.Fatal(string(b), n)
	}
}
