//go:build !linux

package web

import "context"

const seFolder = "/sys/fs/selinux"

func (h *helper) confined(context.Context, string) (string, error) { return "", nil }
