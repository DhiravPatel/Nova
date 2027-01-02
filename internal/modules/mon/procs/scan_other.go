//go:build !linux

package procs

import (
	"context"

	"github.com/nova-desktop/nova/internal/fault"
)

type Scanner struct{}

func NewScanner() *Scanner { return &Scanner{} }

func (*Scanner) Scan() ([]Program, map[string]Unit, error) {
	return nil, nil, fault.Unsupported("The list of programs")
}

type Own struct {
	Key
	File  string  `json:"file"`
	Gone  bool    `json:"gone"`
	Read  float64 `json:"read"`
	Write float64 `json:"write"`

	Connections int `json:"connections"`
}

type OwnScanner struct{}

func (*OwnScanner) Scan() ([]Own, error) { return nil, fault.Unsupported("The list of programs") }

func Do(context.Context, Act) (Result, error) {
	return Result{}, fault.Unsupported("Ending a program")
}
