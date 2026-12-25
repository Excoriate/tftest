//go:build darwin || linux

package tui

// OpenPTY lets the external test ask internal/cli about a real terminal.
// internal/cli imports this package, so a test inside it cannot.
var OpenPTY = openPTY
