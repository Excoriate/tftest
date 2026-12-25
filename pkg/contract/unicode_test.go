package contract

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"

	"github.com/apparentlymart/go-textseg/v15/textseg"
	"github.com/zclconf/go-cty/cty"
)

const (
	unicodePath  = "testdata/unicode/engines.json"
	unicodeBatch = 2000 // characters; an engine takes far longer for all at once
	askedName    = "asked"
	trimName     = "trimspace"
)

var unicodeClasses = []string{"L", "Lu", "Ll", "Lt", "Lm", "Lo", "M", "N", "P", "S", "Z"}

// unicodeAnswers holds code points by answer, such as "upper" for those that upper
// changes, "Lu" for those in the class and "length 3" for the length of a text
// around them. "asked" holds all of them. Each list has the first and last code
// point of its runs, in hexadecimal.
type unicodeAnswers map[string]string

// unicodeCharacters lists every assigned character outside the large uniform blocks.
func unicodeCharacters() []rune {
	uniform := []*unicode.RangeTable{unicode.Han, unicode.Hangul, unicode.Tangut, unicode.Co, unicode.Cs, unicode.Egyptian_Hieroglyphs}
	var out []rune
	for r := rune(0x80); r <= unicode.MaxRune; r++ {
		// Text is normalized when it is read, which replaces some characters.
		if unicode.Is(knownAssigned(), r) && !unicode.In(r, uniform...) && cty.StringVal(string(r)).AsString() == string(r) {
			out = append(out, r)
		}
	}
	return out
}

func lengthProbe(c string) string { return "a" + c + "क्" + c }

func packRunes(rs []rune) string {
	slices.Sort(rs)
	var out []string
	for i := 0; i < len(rs); {
		j := i
		for j+1 < len(rs) && rs[j+1] == rs[j]+1 {
			j++
		}
		out = append(out, fmt.Sprintf("%X-%X", rs[i], rs[j]))
		i = j + 1
	}
	return strings.Join(out, " ")
}

func unpackRunes(t *testing.T, text string) map[rune]bool {
	t.Helper()
	out := map[rune]bool{}
	for _, run := range strings.Fields(text) {
		var first, last rune
		if _, err := fmt.Sscanf(run, "%X-%X", &first, &last); err != nil {
			t.Fatal(err)
		}
		for r := first; r <= last; r++ {
			out[r] = true
		}
	}
	return out
}

func unicodeRecord(t *testing.T) unicodeAnswers {
	t.Helper()
	data, err := os.ReadFile(unicodePath)
	if err != nil {
		t.Fatal(err)
	}
	var packed unicodeAnswers
	if err := json.Unmarshal(data, &packed); err != nil {
		t.Fatal(err)
	}
	return packed
}

// TestUnicodeMatchesRecordedEngines needs no engine. Terraform 1.14.6 and OpenTofu
// 1.9.1 gave the same answers. Each one that differs here has to be one the
// evaluator leaves undecided, so newer Unicode tables, which come with a Go
// release, cannot change a verdict unnoticed.
func TestUnicodeMatchesRecordedEngines(t *testing.T) {
	t.Parallel()
	recorded, lengths := map[string]map[rune]bool{}, map[rune]int64{}
	for name, text := range unicodeRecord(t) {
		recorded[name] = unpackRunes(t, text)
		if count, isLength := strings.CutPrefix(name, lengthName+" "); isLength {
			n, err := strconv.ParseInt(count, 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			for r := range recorded[name] {
				lengths[r] = n
			}
		}
	}
	logic := newLogic()
	ask := func(name, text string) cty.Value {
		logic.doubt = ""
		v, err := logic.functions[name].Call([]cty.Value{cty.StringVal(text)})
		if logic.doubt != "" {
			return cty.DynamicVal
		}
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	// As evalPattern answers, but with each pattern compiled once.
	compiled := map[string]*regexp.Regexp{}
	for _, class := range unicodeClasses {
		compiled[class] = regexp.MustCompile(`\p{` + class + `}`)
		if patternVersioned(compiled[class].String()) {
			t.Errorf("class %s is always undecided", class)
		}
	}
	undecided, asked, total := map[string]int{}, 0, 0
	check := func(r rune, name string, got, want cty.Value) {
		if !got.IsKnown() {
			undecided[name]++
			total++
		} else if !got.RawEquals(want) {
			t.Errorf("%s of %U differs and is not left undecided", name, r)
		}
	}
	chars := unicodeCharacters()
	for _, r := range chars {
		c := string(r)
		check(r, upperName, ask(upperName, c).Equals(cty.StringVal(c)).Not(), cty.BoolVal(recorded[upperName][r]))
		check(r, lowerName, ask(lowerName, c).Equals(cty.StringVal(c)).Not(), cty.BoolVal(recorded[lowerName][r]))
		check(r, trimName, ask(trimName, "a"+c).Equals(cty.StringVal("a")), cty.BoolVal(recorded[trimName][r]))
		versioned := classVersioned(r)
		for _, class := range unicodeClasses {
			got := cty.UnknownVal(cty.Bool)
			if !versioned {
				got = cty.BoolVal(compiled[class].MatchString(c))
			}
			check(r, class, got, cty.BoolVal(recorded[class][r]))
		}
		if !recorded[askedName][r] {
			continue // newer than the record: these engines have it in no class
		}
		asked++
		check(r, lengthName, ask(lengthName, lengthProbe(c)), cty.NumberIntVal(lengths[r]))
		older, err := textseg.TokenCount([]byte(cty.StringVal(lengthProbe(c)).AsString()), textseg.ScanGraphemeClusters)
		if err != nil || int64(older) != lengths[r] {
			t.Errorf("%U: the engines do not count as textseg v15", r)
		}
	}
	t.Logf("%d characters, left undecided: %v", len(chars), undecided)
	if asked < 30_000 || !recorded[askedName]['ɤ'] {
		t.Errorf("the record covers only %d characters", asked)
	}
	if total > len(chars) {
		t.Errorf("%d answers left undecided, which hides more than it should", total)
	}
}

// TestUnicodeRecordIsCurrent asks the installed engines again, which takes minutes.
// Set TFTEST_UNICODE to compare, and TFTEST_RECORD as well to write new answers to
// that directory instead.
func TestUnicodeRecordIsCurrent(t *testing.T) {
	if os.Getenv("TFTEST_UNICODE") == "" {
		t.Skip("TFTEST_UNICODE is not set")
	}
	for _, engine := range engines(t) {
		t.Run(engine.name, func(t *testing.T) {
			found := map[string][]rune{}
			for batch := range slices.Chunk(unicodeCharacters(), unicodeBatch) {
				askUnicode(t, engine.name, batch, found)
			}
			got := unicodeAnswers{}
			for name, rs := range found {
				got[name] = packRunes(rs)
			}
			if dir := os.Getenv("TFTEST_RECORD"); dir != "" {
				data, err := json.MarshalIndent(got, "", " ")
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, engine.name+".json"), append(data, '\n'), 0o600); err != nil {
					t.Fatal(err)
				}
				return
			}
			if !maps.Equal(got, unicodeRecord(t)) {
				t.Errorf("%s answers otherwise than %s", engine.name, unicodePath)
			}
		})
	}
}

// askUnicode adds what an engine answers for some characters to found.
func askUnicode(t *testing.T, engine string, chars []rune, found map[string][]rune) {
	t.Helper()
	dir := t.TempDir()
	lines := make([]string, len(chars))
	for i, r := range chars {
		lines[i] = string(r)
	}
	for name, text := range map[string]string{
		"c.txt":   strings.Join(lines, "\n"),
		"main.tf": "locals {\n  all = file(\"${path.module}/c.txt\")\n  c   = split(\"\\n\", local.all)\n}\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tests := []string{
		`[for c in local.c : tostring(upper(c) != c)]`, `[for c in local.c : tostring(lower(c) != c)]`,
		`[for c in local.c : tostring(trimspace("a${c}") == "a")]`, `[for c in local.c : tostring(length("` + lengthProbe("${c}") + `"))]`,
	}
	for _, class := range unicodeClasses {
		tests = append(tests, `regexall("\\p{`+class+`}", local.all)`)
	}
	cmd := engineCommand(t, engine, "console")
	cmd.Dir, cmd.Stdin = dir, strings.NewReader("base64encode(jsonencode(["+strings.Join(tests, ", ")+"]))\n")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var text string
	var answers [][]string
	if json.Unmarshal(out, &text) != nil {
		t.Fatalf("unexpected output of %d bytes", len(out))
	}
	if data, err := base64.StdEncoding.DecodeString(text); err != nil || json.Unmarshal(data, &answers) != nil || len(answers) != len(tests) {
		t.Fatalf("unexpected output of %d bytes", len(out))
	}
	for i, r := range chars {
		found[askedName] = append(found[askedName], r)
		for k, name := range []string{upperName, lowerName, trimName} {
			if answers[k][i] == "true" {
				found[name] = append(found[name], r)
			}
		}
		count := lengthName + " " + answers[3][i]
		found[count] = append(found[count], r)
	}
	for k, class := range unicodeClasses {
		for _, c := range answers[4+k] {
			found[class] = append(found[class], []rune(c)...)
		}
	}
}
