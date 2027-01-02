package preview

import (
	_ "embed"
	"encoding/base64"
	"html/template"
	"net/http"
	"strconv"
	"strings"
)

// The gate's own pages. Everything variable goes through html/template.

//go:embed border.js
var borderJS string

type words struct{ title, body, next string }

var texts = map[string]words{
	"host":     {"This address leads nowhere", "Previews are only reached under the local names of NOVA.", "Open the preview from NOVA."},
	"method":   {"This request is not possible", "The browser asked for something that previews do not pass on.", "Go back and try another way."},
	"closed":   {"This preview is closed", "It ends when you sign out, when you close it, or when another preview takes its place.", "Open it again from NOVA."},
	"used":     {"This address was used already", "The address of a preview works once and for half a minute, so that nobody else can use it.", "Open the preview again from NOVA."},
	"refused":  {"This preview has ended", "", ""},
	"core":     {"NOVA does not answer right now", "Without NOVA nobody can check who may see this page.", "This page tries again by itself."},
	"foreign":  {"This request came from another page", "Only the preview itself may ask its application for data.", "Open the preview from NOVA."},
	"desktop":  {"NOVA is open under this name", "In this browser NOVA itself is used under the name of the previews. Both must not share a name, because they would share cookies.", "Use NOVA under one name only, and open the preview again."},
	"blocked":  {"The browser blocks this preview", "It does not keep the cookie of a page inside another page.", "Open the preview in its own tab."},
	"silent":   {"Nothing answers on port {port} yet", "The program may still be starting. Nothing was lost.", "This page tries again by itself every two seconds."},
	"language": {"This port is not a web page", "The program on port {port} answers, but not in the language of the web.", "Use the program that belongs to it."},
	"broken":   {"The page did not arrive completely", "The program on port {port} ended the connection.", "Look at its log, and load the page again."},
	"name":     {"This development server accepts only certain names", "", ""},
}

var frameworks = map[string]struct{ name, file, line string }{
	"vite":    {"Vite", "vite.config", "server: { allowedHosts: ['{host}'] }"},
	"webpack": {"webpack", "webpack.config", "devServer: { allowedHosts: ['{host}'] }"},
	"django":  {"Django", "settings.py", "ALLOWED_HOSTS = ['{host}']"},
	"rails":   {"Rails", "config/environments/development.rb", "config.hosts << '{host}'"},
}

var pageT = template.Must(template.New("").Parse(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="robots" content="noindex">{{if .Again}}<meta http-equiv="refresh" content="2">{{end}}<title>{{.Title}}</title>
<style nonce="{{.Nonce}}">:root{color-scheme:light dark}body{font:16px/1.5 system-ui,sans-serif;margin:0;display:grid;min-height:100vh;place-items:center;background:Canvas;color:CanvasText}
main{max-width:34rem;padding:24px}h1{font-size:1.375rem;line-height:1.3;margin:0 0 8px}p{margin:0 0 12px;overflow-wrap:anywhere}code{display:block;padding:12px;border:1px solid GrayText;border-radius:6px;overflow-wrap:anywhere;font:14px/1.5 ui-monospace,monospace}
small{color:GrayText}</style></head><body><main><h1>{{.Title}}</h1>{{if .Body}}<p>{{.Body}}</p>{{end}}{{if .Code}}<code>{{.Code}}</code><p></p>{{end}}<p>{{.Next}}</p></main>
<script nonce="{{.Nonce}}">if(parent!==self)parent.postMessage({novaPreview:{{.Kind}},port:{{.Port}}},{{.Desktop}})</script></body></html>`))

var borderT = template.Must(template.New("").Parse(`<!doctype html><html lang="en"><head><meta charset="utf-8"><title>Border test</title></head><body><p>NOVA tests the border between previews and itself.</p>
<script nonce="{{.Nonce}}">const NOVA={desktop:{{.Desktop}},id:{{.ID}},canary:{{.Canary}}};</script><script nonce="{{.Nonce}}">{{.Script}}</script></body></html>`))

type view struct {
	Title, Body, Next, Code, Nonce, Desktop, Kind string
	Port                                          int
	Again                                         bool
}

func (g *Gate) page(w http.ResponseWriter, r *http.Request, status int, p Pass, kind string) {
	g.pageWith(w, r, status, p, kind, "", "")
}

func (g *Gate) pageWith(w http.ResponseWriter, r *http.Request, status int, p Pass, kind, body, next string) {
	t := texts[kind]
	fill := strings.NewReplacer("{port}", strconv.Itoa(p.Port))
	v := view{Title: fill.Replace(t.title), Body: fill.Replace(t.body), Next: t.next, Kind: kind, Port: p.Port, Again: kind == "silent" || kind == "core"}
	if kind == "refused" {
		v.Body, v.Next = body, next
	}
	g.write(w, r, status, p, v)
}

func (g *Gate) framework(w http.ResponseWriter, r *http.Request, p Pass, name string) {
	f := frameworks[name]
	host, _, _ := strings.Cut(r.Host, ":")
	if p.Name != NameOutside {
		host = "localhost"
	}
	g.write(w, r, 403, p, view{Title: texts["name"].title, Body: "It looks like " + f.name + ". Add this to " + f.file + " and start it again:",
		Code: strings.ReplaceAll(f.line, "{host}", host), Next: "Or let NOVA use the other name for the application.", Kind: "name", Port: p.Port})
}

func nonce() string { return base64.StdEncoding.EncodeToString(random(18)) }

func (g *Gate) write(w http.ResponseWriter, r *http.Request, status int, p Pass, v view) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	if d := r.Header.Get("Sec-Fetch-Dest"); d != "" && d != "document" && d != "iframe" || r.Header.Get("Upgrade") != "" {
		h.Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(v.Title + ". " + v.Next + "\n"))
		return
	}
	v.Nonce = nonce()
	if p.Desktop != "" && p.Where == Window {
		v.Desktop = p.Desktop
	}
	csp := "default-src 'none'; base-uri 'none'; form-action 'none'; style-src 'nonce-" + v.Nonce + "'; script-src 'nonce-" + v.Nonce + "'; frame-ancestors 'self'"
	if v.Desktop != "" {
		csp += " " + v.Desktop
	} else if g.shared {
		v.Desktop = "/" // the message stays on this origin
	} else {
		// Nothing is known about this browser. These pages hold nothing worth
		// protecting, and a desktop on this computer shall be able to show
		// them; the message only names the kind of page.
		csp += " http://localhost:* http://127.0.0.1:*"
		v.Desktop = "*"
	}
	h.Set("Content-Security-Policy", csp)
	h.Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = pageT.Execute(w, v)
}

func (g *Gate) border(w http.ResponseWriter, p Pass) {
	n := nonce()
	h := w.Header()
	// Connections are allowed on purpose: the browser's border shall stop
	// them, not this page.
	h.Set("Content-Security-Policy", "default-src 'none'; base-uri 'none'; script-src 'nonce-"+n+"'; connect-src *; worker-src 'self'; form-action 'none'; frame-ancestors "+p.Desktop)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Type", "text/html; charset=utf-8")
	_ = borderT.Execute(w, map[string]any{"Nonce": n, "Desktop": p.Desktop, "ID": p.ID, "Canary": p.Canary, "Script": template.JS(borderJS)}) //nolint:gosec // made here, not by visitors
}
