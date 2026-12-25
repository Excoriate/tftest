//go:build race

package tui

// The race detector makes each module many times slower and adds nothing to a
// random search, so it gets fewer.
const randomModules = 30
