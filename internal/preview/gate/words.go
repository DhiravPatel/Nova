package gate

import (
	"crypto/sha256"
	"encoding/base64"
	"html/template"
	"net/http"
)

// All texts of the gate's pages. They tell a stranger nothing about what is
// behind the gate, not even that it is NOVA.
type words struct{ title, body, link string }

var texts = map[string]words{
	"password": {"This address is protected", "Enter the password to go on.", ""},
	"foreign":  {"This request came from another page", "For your protection it was not carried out.", "Go to the sign-in"},
	"used":     {"This sign-in is no longer valid", "A sign-in link works once and only for a short time.", "Sign in again"},
	"blocked":  {"Your browser keeps no cookies for this address", "One cookie is needed to remember that you signed in. Allow cookies for this address, then try again.", "Try again"},
	"leave":    {"Sign out", "You will need to sign in again to use this address.", ""},
	"left":     {"You are signed out", "Close this page if others use this device.", "Sign in again"},
	"half":     {"You are signed out in this browser", "The server could not confirm it. If you think that somebody else has your sign-in, tell the person who runs this address.", ""},
	"core":     {"Sign-in is not possible right now", "The address stays closed until the server can check who you are. Try again in a few seconds.", ""},
	"nothing":  {"There is nothing here", "Check the address.", ""},
}

const (
	textLabel  = "Password"
	textEnter  = "Continue"
	textLeave  = "Sign out"
	textWrong  = "This password is not right. Check it and try again."
	textSlow   = "Too many attempts. Wait a moment, then try again."
	textErrors = "Error: "
)

type view struct {
	Kind, To, Wrong string
	Ask, Leave      bool
}

const style = `:root{color-scheme:light dark;--back:#f6f7f9;--card:#fff;--text:#1b1f24;--soft:#59636e;--line:#7d8590;--act:#1f5fbf;--on:#fff;--bad:#b42318}` +
	`@media(prefers-color-scheme:dark){:root{--back:#111418;--card:#1b1f24;--text:#eef1f4;--soft:#aab2bc;--line:#7d8590;--act:#8db8ff;--on:#0b1a33;--bad:#ffa198}}` +
	`*{box-sizing:border-box}body{font:16px/1.5 system-ui,sans-serif;margin:0;min-height:100vh;display:grid;place-items:center;padding:16px;background:var(--back);color:var(--text)}` +
	`main{width:100%;max-width:26rem;background:var(--card);padding:24px;border-radius:12px}h1{font-size:1.375rem;line-height:1.3;margin:0 0 8px}p{margin:0 0 16px;color:var(--soft)}` +
	`label{display:block;font-weight:600;margin:0 0 4px}input{display:block;width:100%;font:inherit;min-height:44px;padding:8px 12px;margin:0 0 16px;border:1px solid var(--line);border-radius:8px;background:var(--card);color:var(--text)}` +
	`button,a{display:inline-block;font:inherit;font-weight:600;min-height:44px;padding:9px 20px;border:1px solid transparent;border-radius:8px;background:var(--act);color:var(--on);text-decoration:none;cursor:pointer}` +
	`:focus-visible{outline:3px solid var(--act);outline-offset:2px}#wrong{color:var(--bad);margin:0 0 8px}`

var page = template.Must(template.New("").Parse(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="robots" content="noindex">` +
	`<title>{{if .Wrong}}{{.Error}}{{end}}{{.Title}}</title><style>` + style + `</style></head><body><main><h1>{{.Title}}</h1><p>{{.Body}}</p>` +
	`{{if .Ask}}<form method="post" action="{{.Action}}"><label for="password">{{.Label}}</label>{{if .Wrong}}<p id="wrong" role="alert">{{.Wrong}}</p>{{end}}` +
	`<input id="password" name="password" type="password" autocomplete="current-password" maxlength="1000" required autofocus{{if .Wrong}} aria-invalid="true" aria-describedby="wrong"{{end}}>` +
	`<button>{{.Enter}}</button></form>{{end}}` +
	`{{if .Leave}}<form method="post"><button>{{.LeaveText}}</button></form>{{end}}` +
	`{{if .Link}}<a href="{{.Action}}">{{.Link}}</a>{{end}}</main></body></html>`))

var policy = func() string {
	sum := sha256.Sum256([]byte(style))
	return "default-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'; style-src 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}()

func show(w http.ResponseWriter, r *http.Request, status int, v view) {
	if r.Header.Get("Upgrade") != "" || r.Header.Get("Sec-Fetch-Mode") != "" && r.Header.Get("Sec-Fetch-Mode") != "navigate" {
		plain(w, status)
		return
	}
	t := texts[v.Kind]
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", policy)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	if v.Ask || v.Leave {
		// With no-referrer a browser sends "Origin: null" with the form, and
		// ownForm could not recognise it.
		h.Set("Referrer-Policy", "same-origin")
	}
	if status == http.StatusServiceUnavailable {
		h.Set("Retry-After", "5")
	}
	w.WriteHeader(status)
	_ = page.Execute(w, map[string]any{"Title": t.title, "Body": t.body, "Link": t.link, "Action": template.URL(startAt(v.To)), "Ask": v.Ask, "Leave": v.Leave, //nolint:gosec // made here, not by visitors
		"Wrong": v.Wrong, "Error": textErrors, "Label": textLabel, "Enter": textEnter, "LeaveText": textLeave})
}
