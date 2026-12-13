//go:build companion && !root

package core

import "github.com/Alex4386/scr01tray/internal/companion"

// Without the root tag, commands run as the app.
var hostShell companion.Shell = companion.LocalShell

const rootSupported = false
