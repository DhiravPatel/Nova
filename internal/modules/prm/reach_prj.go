package prm

import "github.com/nova-desktop/nova/internal/core"

func init() {
	also(map[string]core.Reach{
		"projects.variables.earlier": at("project:project"),
		"projects.members":           at("project:project"),
		"projects.members.set":       at("project:project"),
		"projects.members.remove":    at("project:project"),
		"projects.readiness":         at("project:project"),
		"projects.readiness.level":   at("project:project"),
		"projects.readiness.decide":  at("project:project"),
		"projects.rest.look":         at("project:project"),
		"projects.rest":              at("project:project"),
		"projects.wake":              at("project:project"),
	})
}
