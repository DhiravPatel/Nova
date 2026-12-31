package dbs

import (
	"strconv"
	"strings"

	"github.com/nova-desktop/nova/internal/db/recipe"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
)

// admit creates an account whose name begins with nova_, or gives it a new
// password and exactly these rights (DBS-01-E1). No other account is touched.
func (h *helper) admit(c *ops.Call, in AdmitIn) (out AdmitOut, err error) {
	out = AdmitOut{Account: in.Account, Databases: []string{}}
	// Refused before anything is called.
	switch in.Kind {
	case recipe.Postgres:
		_, err = recipe.AdmitPostgres(in.Account, in.Verifier, in.Rights)
	case recipe.MySQL, recipe.MariaDB:
		_, err = recipe.AdmitMySQL(in.Account, in.Password, in.Rights, nil)
	default:
		err = badKind()
	}
	if err != nil {
		return out, err
	}
	e, err := h.enter(c, in.Which)
	if err != nil {
		return out, err
	}
	failed := func(err error) error {
		return told(err, "DBS-ADMIT", "The account could not be created.", in.Password, in.Verifier)
	}
	text := ""
	if in.Kind == recipe.Postgres {
		major, _, _ := strings.Cut(e.Version, ".")
		if n, _ := strconv.Atoi(major); n < 14 && in.Rights != recipe.Admin {
			return out, fault.New(409, "DBS-TOO-OLD", "This version of PostgreSQL has no rights for reading or writing everything.", "Use version 14 or newer, or enter access data.")
		}
		text, err = recipe.AdmitPostgres(in.Account, in.Verifier, in.Rights)
	} else {
		var l string
		if l, err = e.script(c, recipe.Databases); err != nil {
			return out, failed(err)
		}
		if in.Rights != recipe.Admin {
			for d := range strings.Lines(l) {
				out.Databases = append(out.Databases, strings.TrimSuffix(d, "\n"))
			}
		}
		text, err = recipe.AdmitMySQL(in.Account, in.Password, in.Rights, out.Databases, "localhost", "127.0.0.1")
	}
	if err != nil {
		return out, err
	}
	if _, err := e.script(c, text); err != nil {
		return out, failed(err)
	}
	return out, nil
}
