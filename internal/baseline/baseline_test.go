package baseline

import (
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
)

func TestEveryPartChangesTheFingerprint(t *testing.T) {
	parts := []string{"coverage", "a/tftest.yaml", "code", "subject", "a", "message", "source"}
	build := func(p []string) string { return NewEntry(p[0], p[1], p[2], p[3], p[4], p[5], p[6]).Fingerprint }
	base := build(parts)
	for i := range parts {
		changed := append([]string{}, parts...)
		changed[i] += "x"
		if build(changed) == base {
			t.Errorf("part %d is not in the fingerprint", i)
		}
	}
	if NewEntry("c", "p", "ab", "c", "", "", "").Fingerprint == NewEntry("c", "p", "a", "bc", "", "", "").Fingerprint {
		t.Error("parts run into each other")
	}
}

func TestParseIsStrict(t *testing.T) {
	want := []Entry{NewEntry("lint", "z", "c", "s", "", "", ""), NewEntry("lint", "a", "c", "s", "", "", "")}
	data, err := Encode(want)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Parse(data)
	if err != nil || len(got) != 2 || got[0] != want[1] || got[1] != want[0] {
		t.Fatalf("%v, %v", got, err)
	}
	good := string(data)
	for name, doc := range map[string]string{
		"empty":          "",
		"object":         "{}",
		"no failures":    `{"version":1}`,
		"null failures":  `{"version":1,"failures":null}`,
		"other version":  strings.Replace(good, `"version": 1`, `"version": 2`, 1),
		"unknown field":  strings.Replace(good, `"version"`, `"extra": 1, "version"`, 1),
		"no fingerprint": strings.Replace(good, want[0].Fingerprint, "", 1),
		"merge conflict": "<<<<<<< HEAD\n" + good,
		"two documents":  good + good,

		"failures twice":        strings.TrimSuffix(good, "}\n") + `, "failures": []}`,
		"failures twice, first": strings.Replace(good, `"failures"`, `"failures": [], "failures"`, 1),
		"version twice":         strings.Replace(good, `"version"`, `"version": 1, "version"`, 1),
		"entry field twice":     strings.Replace(good, `"code"`, `"code": "x", "code"`, 1),
		"other letters":         strings.Replace(good, `"failures"`, `"Failures"`, 1),
		"other letters inside":  strings.Replace(good, `"code"`, `"CODE"`, 1),
		"unknown entry field":   strings.Replace(good, `"code"`, `"extra": 1, "code"`, 1),
		"null field":            strings.Replace(good, `"code": "c"`, `"code": null`, 1),
		"not UTF-8":             strings.Replace(good, `"path": "a"`, "\"path\": \"a\xff\"", 1),
	} {
		if doc == good {
			t.Errorf("%s: the document is a good one", name)
		}
		if entries, err := Parse([]byte(doc)); err == nil {
			t.Errorf("%s: accepted %v", name, entries)
		}
	}
}

func TestSourceTellsRulesApart(t *testing.T) {
	src := []byte("variable \"n\" {\n  validation {\n    condition = (\n      var.n > 1)\n    error_message = \"m\"\n  }\n  validation {\n    condition = var.n < 9\n    error_message = \"m\"\n  }\n}\n")
	at := func(line, offset int) hcl.Range {
		return hcl.Range{Filename: "a.tf", Start: hcl.Pos{Line: line, Column: 3, Byte: offset}}
	}
	first, ok1 := Source(src, at(2, 17))
	second, ok2 := Source(src, at(7, 17+strings.Index(string(src[17:]), "\n  validation")+3))
	if !ok1 || !ok2 || first == second || !strings.Contains(first, "var.n > 1") || !strings.Contains(second, "var.n < 9") {
		t.Fatalf("%q, %q", first, second)
	}
	if header, ok := Source(src, at(1, 0)); !ok || header != `variable "n" {` {
		t.Fatalf("%q", header)
	}
	for _, line := range []int{0, 12, 99} {
		if got, ok := Source(src, at(line, 0)); ok {
			t.Errorf("line %d gave %q", line, got)
		}
	}
	windows := []byte(strings.ReplaceAll(string(src), "\n", "\r\n"))
	if got, _ := Source(windows, hcl.Range{Filename: "a.tf", Start: hcl.Pos{Line: 2, Column: 3, Byte: 18}}); got != first {
		t.Errorf("line endings changed the source: %q", got)
	}
}
