//go:build cgo && (android || jni) && !companion

package main

import "github.com/Alex4386/scr01tray/internal/core"

// Without the companion tag nothing asks the app.
var setHost = func(core.HostFunc) {}
