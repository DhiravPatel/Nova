//go:build !linux

package svc

// Only /proc tells how a program was started.
func programs() ([]Program, error) { return []Program{}, nil }
func take(Take) (Taken, error)     { return Taken{}, errOver }
