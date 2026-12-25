package ui

import (
	"bytes"
	"strings"
	"unicode"

	"github.com/Excoriate/tftest/internal/terminal"
	"github.com/hashicorp/hcl/v2"
)

const (
	ellipsis = "..."
	tabStop  = 4
)

// wide lists the blocks terminals draw in two columns.
var wide = &unicode.RangeTable{
	R16: []unicode.Range16{
		{Lo: 0x1100, Hi: 0x115F, Stride: 1},
		{Lo: 0x231A, Hi: 0x231B, Stride: 1},
		{Lo: 0x23E9, Hi: 0x23EC, Stride: 1},
		{Lo: 0x2705, Hi: 0x2705, Stride: 1},
		{Lo: 0x274C, Hi: 0x274C, Stride: 1},
		{Lo: 0x2E80, Hi: 0x303E, Stride: 1},
		{Lo: 0x3041, Hi: 0xA4CF, Stride: 1},
		{Lo: 0xA960, Hi: 0xA97C, Stride: 1},
		{Lo: 0xAC00, Hi: 0xD7A3, Stride: 1},
		{Lo: 0xF900, Hi: 0xFAFF, Stride: 1},
		{Lo: 0xFE30, Hi: 0xFE6F, Stride: 1},
		{Lo: 0xFF01, Hi: 0xFF60, Stride: 1},
		{Lo: 0xFFE0, Hi: 0xFFE6, Stride: 1},
	},
	R32: []unicode.Range32{
		{Lo: 0x1F300, Hi: 0x1F64F, Stride: 1},
		{Lo: 0x1F680, Hi: 0x1F6FF, Stride: 1},
		{Lo: 0x1F900, Hi: 0x1F9FF, Stride: 1},
		{Lo: 0x1FA70, Hi: 0x1FAFF, Stride: 1},
		{Lo: 0x20000, Hi: 0x3FFFD, Stride: 1},
	},
}

func runeWidth(r rune) int {
	switch {
	case unicode.In(r, unicode.Mn, unicode.Me):
		return 0
	case unicode.Is(wide, r):
		return 2
	}
	return 1
}

func cells(s string) int {
	n := 0
	for _, r := range s {
		n += runeWidth(r)
	}
	return n
}

func pad(s string, width int) string {
	return s + strings.Repeat(" ", max(0, width-cells(s)))
}

// wrap breaks text at spaces, and inside a word only when the word cannot fit.
func wrap(s string, width int) []string {
	width = max(width, 2)
	var lines []string
	line, used := "", 0
	flush := func() {
		if used > 0 {
			lines = append(lines, line)
		}
		line, used = "", 0
	}
	for _, word := range strings.Fields(s) {
		n := cells(word)
		if used > 0 && used+1+n > width {
			flush()
		}
		if used > 0 {
			line += " "
			used++
		}
		for _, r := range word {
			w := runeWidth(r)
			if used+w > width {
				flush()
			}
			line += string(r)
			used += w
		}
	}
	flush()
	return lines
}

// sourceLine returns one line and its byte offset in the file.
func sourceLine(src []byte, number int) (line []byte, start int, ok bool) {
	if number < 1 {
		return nil, 0, false
	}
	for ; number > 1; number-- {
		i := bytes.IndexByte(src[start:], '\n')
		if i < 0 {
			return nil, 0, false
		}
		start += i + 1
	}
	line, _, _ = bytes.Cut(src[start:], []byte{'\n'})
	line = bytes.TrimRight(line, " \t\r")
	return line, start, len(line) > 0
}

// lineOffset converts a position to a byte offset in its line. HCL columns
// count characters, so its byte offset is preferred when it fits the line.
func lineOffset(line []byte, start int, p hcl.Pos) int {
	if at := p.Byte - start; at >= 0 && at <= len(line) && (at > 0 || p.Column <= 1) {
		return at
	}
	column := 0
	for i, r := range string(line) {
		if runeWidth(r) > 0 {
			column++
		}
		if column >= p.Column {
			return i
		}
	}
	return len(line)
}

type glyph struct {
	text   string
	width  int
	marked bool
}

func span(gs []glyph) int {
	n := 0
	for _, g := range gs {
		n += g.width
	}
	return n
}

// excerpt fits a source line into room columns, keeping the first marked
// character visible, and returns the carets that belong underneath.
func excerpt(line []byte, from, to, room int) (code, marks string) {
	gs := make([]glyph, 0, len(line)+1)
	first, column := -1, 0
	for i, r := range string(line) {
		marked := i >= from && i < max(to, from+1)
		if first < 0 && !marked && unicode.IsSpace(r) && len(gs) == 0 {
			column++
			continue // indentation carries no information in a one-line excerpt
		}
		g := glyph{terminal.Clean(string(r)), runeWidth(r), marked}
		if r == '\t' {
			g.width = tabStop - column%tabStop
			g.text = strings.Repeat(" ", g.width)
		}
		if g.text == "" {
			g.width = 0
		}
		if marked && first < 0 {
			first = len(gs)
		}
		column += g.width
		gs = append(gs, g)
	}
	if first < 0 { // a position just after the last character
		first = len(gs)
		gs = append(gs, glyph{" ", 1, true})
	}
	gs = fit(gs, first, room)
	var b, m strings.Builder
	mark := "^"
	for _, g := range gs {
		b.WriteString(g.text)
		for range g.width {
			if !g.marked {
				m.WriteByte(' ')
				continue
			}
			m.WriteString(mark)
			mark = "~"
		}
	}
	return strings.TrimRight(b.String(), " "), strings.TrimRight(m.String(), " ")
}

func fit(gs []glyph, first, room int) []glyph {
	if span(gs) <= room {
		return gs
	}
	cut := glyph{ellipsis, len(ellipsis), false}
	if span(gs[:first])+room/2 > room {
		drop := 0
		for span(gs[drop:first]) > room/4 {
			drop++
		}
		gs = append([]glyph{cut}, gs[drop:]...)
	}
	if span(gs) <= room {
		return gs
	}
	end, used := 0, 0
	for used+gs[end].width <= room-cut.width {
		used += gs[end].width
		end++
	}
	return append(gs[:end:end], cut)
}
