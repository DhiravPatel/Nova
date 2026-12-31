//go:build !linux

package web

func sealed(string) (where, why string, err error) { return "", "", nil }
