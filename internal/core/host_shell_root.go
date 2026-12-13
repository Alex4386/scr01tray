//go:build companion && root

package core

import "github.com/Alex4386/scr01tray/internal/companion"

// With the root tag, commands go through su when KernelSU granted it, and run as the
// app otherwise.
var hostShell companion.Shell = companion.RootShell

const rootSupported = true
