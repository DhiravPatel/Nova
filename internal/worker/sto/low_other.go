//go:build !linux

package sto

import (
	"context"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/sto/stoapi"
)

func gentle() {}

func writers(context.Context) ([]stoapi.Writer, error) { return []stoapi.Writer{}, nil }

func hold(stoapi.HoldIn) error { return fault.Unsupported("Pausing a program") }

func readsNoted(int) bool { return true }
