package cli

import (
	"os"

	"golang.org/x/term"
)

const (
	formatPretty = "pretty"
	formatText   = "text"
	colorAuto    = "auto"
	colorAlways  = "always"
	colorNever   = "never"
)

// Terminal says whether a person is watching. The zero value is a pipe.
type Terminal struct {
	Input  bool // stdin is a keyboard, so nothing was piped in
	Output bool // stdout is a screen
	Color  bool // the screen wants color
	Width  int  // columns; 0 when unknown
	Height int  // rows; 0 when unknown
}

// DetectTerminal looks at the real streams once, at the edge of the program.
func DetectTerminal(in, out *os.File, getenv func(string) string) Terminal {
	t := Terminal{Input: isTerminal(in), Output: isTerminal(out)}
	if t.Output {
		t.Width, t.Height, _ = term.GetSize(int(out.Fd())) //nolint:gosec // descriptors fit in int
	}
	t.Color = wantsColor(t.Output, getenv)
	return t
}

func isTerminal(f *os.File) bool { return term.IsTerminal(int(f.Fd())) } //nolint:gosec // descriptors fit in int

func wantsColor(screen bool, getenv func(string) string) bool {
	return screen && getenv("NO_COLOR") == "" && getenv("TERM") != "dumb"
}

// present applies the terminal to what the user asked for. An explicit flag wins.
func (t Terminal) present(format, color string) (string, bool) {
	if format == "" {
		format = formatText
		if t.Output {
			format = formatPretty
		}
	}
	return format, color == colorAlways || (color == colorAuto && t.Color)
}
