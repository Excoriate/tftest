package ui

import "github.com/Excoriate/tftest/pkg/diagnostic"

const (
	bold = "1"
	dim  = "2"
	cyan = "36"
)

// palette is the only producer of escape sequences. Paint text after it has
// been measured and wrapped, so colour never changes the layout.
type palette bool

func (p palette) paint(sgr, s string) string {
	if !p || s == "" {
		return s
	}
	return "\x1b[" + sgr + "m" + s + "\x1b[0m"
}

func (p palette) status(s diagnostic.Status, text string) string {
	sgr := "1;33" // UNKNOWN: yellow, never green
	switch s {
	case diagnostic.Pass:
		sgr = "1;32"
	case diagnostic.Fail:
		sgr = "1;31"
	case diagnostic.Error:
		sgr = "1;35"
	}
	return p.paint(sgr, text)
}
