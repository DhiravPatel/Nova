//go:build !linux

package logs

func written() []held { return nil }
