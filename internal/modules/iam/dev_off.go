//go:build !novadev

package iam

import "github.com/nova-desktop/nova/internal/core"

// DevBuild is false in every version that is given to people. The development
// sign-in is not part of them.
const DevBuild = false

func registerDev(*Module) {}

// Dev tells whether the development sign-in exists.
func Dev(*core.Kernel) bool { return false }
