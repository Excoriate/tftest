package terminal

import "testing"

func TestClean(t *testing.T) {
	for in, want := range map[string]string{
		"plain é 世界 e\u0301":   "plain é 世界 e\u0301",
		"a\tb\nc\r\nd":         "a b c  d",
		"\x1b[2J\x07\x7f":      "\uFFFD[2J\uFFFD\uFFFD",
		"\u009b31m":            "\uFFFD31m",
		"\u202Egnp.exe\u202C":  "\uFFFDgnp.exe\uFFFD",
		"\u200b\u2066\ufeffx":  "\uFFFD\uFFFD\uFFFDx",
		"\u2028x\u2029":        "\uFFFDx\uFFFD",
		"\u2764\uFE0F":         "\u2764",
		"bad\xff":              "bad\uFFFD",
		"\U000E0041tag hidden": "\uFFFDtag hidden",
	} {
		if got := Clean(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}
