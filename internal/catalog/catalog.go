// Package catalog holds what tools/specgen.py read from the specification:
// features, permissions, roles, events, settings, error texts and alert rules.
package catalog

import (
	"embed"
	"encoding/json"
	"fmt"
	"slices"
)

//go:embed data/*.json
var files embed.FS

type Feature struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Module      string   `json:"module"`
	Release     string   `json:"release"`
	Permissions []string `json:"permissions"`
	Risk        string   `json:"risk"`
	Fresh       bool     `json:"fresh"`
	// API is the line "Through the interface for programs": "Yes", "No" or
	// "No, on purpose".
	API string `json:"api"`
}

type Permission struct {
	Name   string   `json:"name"`
	Allows string   `json:"allows"`
	Roles  []string `json:"roles"`
	Scope  string   `json:"scope"`
}

type Error struct {
	Code string `json:"code"`
	When string `json:"when"`
	Says string `json:"says"`
	Next string `json:"next"`
}

type Setting struct {
	Key     string `json:"key"`
	Module  string `json:"module"`
	Name    string `json:"name"`
	Meaning string `json:"meaning"`
	Default string `json:"default"`
	Allowed string `json:"allowed"`
}

type Event struct {
	Name    string `json:"name"`
	By      string `json:"by"`
	Carries string `json:"carries"`
}

type AlertRule struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Module    string `json:"module"`
	Condition string `json:"condition"`
	After     string `json:"after"`
	Severity  string `json:"severity"`
	First     string `json:"first"`
}

var (
	Features    = index("features", func(f Feature) string { return f.ID })
	Permissions = index("permissions", func(p Permission) string { return p.Name })
	Errors      = index("errors", func(e Error) string { return e.Code })
	Settings    = index("settings", func(s Setting) string { return s.Key })
	Events      = index("events", func(e Event) string { return e.Name })
	AlertRules  = load[AlertRule]("alertrules")
)

// Roles in the order of the specification, strongest first.
var Roles = []string{"Owner", "Administrator", "Developer", "Operator", "Viewer", "Guest"}

// RoleHas reports whether a built-in role starts with a permission.
func RoleHas(role, permission string) bool {
	p, ok := Permissions[permission]
	return ok && slices.Contains(p.Roles, role)
}

func load[T any](name string) []T {
	b, err := files.ReadFile("data/" + name + ".json")
	if err != nil {
		panic(err)
	}
	var out []T
	if err := json.Unmarshal(b, &out); err != nil {
		panic(fmt.Errorf("catalog %s: %w", name, err))
	}
	return out
}

func index[T any](name string, key func(T) string) map[string]T {
	list := load[T](name)
	m := make(map[string]T, len(list))
	for _, v := range list {
		m[key(v)] = v
	}
	return m
}
