// Package terminal decides what text from files, arguments and results may reach
// a person's screen.
package terminal

import (
	"strings"
	"unicode"
)

// Unsafe reports a character that can drive a terminal, forge a line, or hide or
// reorder the text around it, as a right-to-left override does.
func Unsafe(r rune) bool {
	return unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp)
}

// Clean makes text safe to print on one line. Tabs and line ends become spaces.
// Other unsafe characters and invalid UTF-8 become a visible replacement.
func Clean(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\t' || r == '\n' || r == '\r':
			return ' '
		case r == '\uFE0F': // emoji selector: terminals disagree on its width
			return -1
		case Unsafe(r):
			return unicode.ReplacementChar
		}
		return r
	}, s)
}
