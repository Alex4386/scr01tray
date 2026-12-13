//go:build companion && !terminal

package companion

// Without the terminal tag, OpenTerminal stays Unimplemented.
const terminalAvailable = false
