package guard

import (
	"encoding/json"
	"slices"
	"strings"
)

// Limits that NOVA sets where nothing was asked for.
const (
	StandardMemory  = 512 << 20
	StandardRetries = 5
)

// Tighten fills in what the table of chapter 3.6 says NOVA sets by itself:
// gaining rights is switched off for everybody, and people without
// administrator rights get a limit for memory and for restarts, and the mark
// of their project. The result has to go through Check like any other body.
// It is for creating containers; those that exist are not changed.
func Tighten(body []byte, project string, admin bool) ([]byte, error) {
	var top, host map[string]json.RawMessage
	if _, err := object(body); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(body, &top); err != nil {
		return nil, err
	}
	if raw, ok := top["HostConfig"]; ok {
		if _, err := object(raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &host); err != nil {
			return nil, err
		}
	}
	if top == nil {
		top = map[string]json.RawMessage{}
	}
	if host == nil {
		host = map[string]json.RawMessage{}
	}
	put := func(m map[string]json.RawMessage, k string, v any) {
		b, _ := json.Marshal(v) // texts, numbers and lists of them
		m[k] = b
	}
	read := func(k string, v any) error {
		if raw, ok := host[k]; ok {
			return json.Unmarshal(raw, v)
		}
		return nil
	}
	var opts []string
	var memory int64
	var restart struct {
		Name              string
		MaximumRetryCount int
	}
	for k, v := range map[string]any{"SecurityOpt": &opts, "Memory": &memory, "RestartPolicy": &restart} {
		if err := read(k, v); err != nil {
			return nil, err
		}
	}
	if !slices.ContainsFunc(opts, func(s string) bool { _, ok := gainOff(s); return ok }) {
		put(host, "SecurityOpt", append(opts, "no-new-privileges"))
	}
	if !admin {
		if memory <= 0 {
			put(host, "Memory", StandardMemory)
		}
		if n := restart.Name; n == "always" || n == "unless-stopped" || n == "on-failure" && restart.MaximumRetryCount <= 0 {
			restart.Name, restart.MaximumRetryCount = "on-failure", StandardRetries
			put(host, "RestartPolicy", restart)
		}
	}
	if project != "" {
		labels := map[string]string{}
		if raw, ok := top["Labels"]; ok {
			if err := json.Unmarshal(raw, &labels); err != nil {
				return nil, err
			}
		}
		if labels == nil {
			labels = map[string]string{}
		}
		for k := range labels {
			if strings.HasPrefix(k, "org.nova.") {
				delete(labels, k)
			}
		}
		labels["org.nova.project"] = project
		put(top, "Labels", labels)
	}
	put(top, "HostConfig", host)
	return json.Marshal(top)
}
