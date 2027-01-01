package prm

import "github.com/nova-desktop/nova/internal/core"

func init() {
	also(map[string]core.Reach{
		"api.about":          own(),
		"api.describe":       own(),
		"api.enough":         itself(),
		"api.functions.get":  own(),
		"api.functions.list": own(),
		"api.objects.list":   itself(),
		"api.uses.list":      own(),
	})
}
