//go:build !linux

package svc

import "time"

func changed(string) (time.Time, bool) { return time.Time{}, false }
