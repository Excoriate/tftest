package contract

import (
	"regexp"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/apparentlymart/go-textseg/v15/textseg"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/function"
	"github.com/zclconf/go-cty/cty/function/stdlib"
	"golang.org/x/text/unicode/norm"
	"golang.org/x/text/unicode/rangetable"
)

// Engines carry the Unicode tables of the Go release and libraries they were built
// with. Those of Terraform up to 1.17.3 and OpenTofu before 1.13 are Unicode 15; later
// ones and this package may have newer tables. Where the answer for a text depends on that, the
// functions below give a doubt, which leaves the case undecided.
const (
	engineUnicode = "15.0.0"
	versionedText = "how a text compares depends on the Unicode version of the engine"
)

var engineAssigned = sync.OnceValue(func() *unicode.RangeTable { return rangetable.Assigned(engineUnicode) })
var knownAssigned = sync.OnceValue(func() *unicode.RangeTable { return rangetable.Assigned(unicode.Version) })

// recategorized characters kept their code point and changed their class since
// engineUnicode. TestUnicodeMatchesEngines compares every character and fails if
// one is missing.
var recategorized = map[rune]bool{'\u0295': true}

// caseVersioned reports a character whose upper or lower case mapping depends on
// the version: it or its counterpart is newer, or nobody has assigned it yet.
func caseVersioned(r rune) bool {
	if r <= unicode.MaxLatin1 {
		return false
	}
	recent := !unicode.Is(engineAssigned(), r)
	for _, other := range []rune{unicode.ToLower(r), unicode.ToUpper(r)} {
		if other != r && (recent || !unicode.Is(engineAssigned(), other)) {
			return true
		}
	}
	return recent && !unicode.Is(knownAssigned(), r)
}

// classVersioned reports a character that a class such as \p{L}, or a match that
// ignores case, may treat differently.
func classVersioned(r rune) bool {
	return r > unicode.MaxLatin1 && (recategorized[r] || !unicode.Is(engineAssigned(), r) || caseVersioned(r))
}

func evalCase(f function.Function, d doubter) function.Function {
	return function.New(&function.Spec{Params: f.Params(), Type: function.StaticReturnType(cty.String), RefineResult: notNull, Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
		if strings.ContainsFunc(args[0].AsString(), caseVersioned) {
			return d(caseDoubt)
		}
		return f.Call(args)
	}})
}

// textLength counts characters as a reader sees them, if both versions agree.
func textLength(text cty.Value, d doubter) (cty.Value, error) {
	count, err := stdlib.Strlen(text)
	if err != nil {
		return count, err
	}
	older, err := textseg.TokenCount([]byte(text.AsString()), textseg.ScanGraphemeClusters)
	if err != nil || count.RawEquals(cty.NumberIntVal(int64(older))) {
		return count, err
	}
	return d(lengthDoubt)
}

var (
	classInPattern = regexp.MustCompile(`\\[pP](\{\^?([^}]*)\}|.)`)
	foldInPattern  = regexp.MustCompile(`\(\?[a-zA-Z]*i`)
)

// patternVersioned reports a pattern that names a class older engines lack.
func patternVersioned(pattern string) bool {
	for _, found := range classInPattern.FindAllStringSubmatch(pattern, -1) {
		name := found[2]
		if name == "" {
			name = found[1]
		}
		table := unicode.Categories[name]
		if table == nil {
			table = unicode.Scripts[name]
		}
		if name == "Any" {
			continue
		}
		if table == nil || name == "Cn" || name == "LC" || !overlaps(table, engineAssigned()) {
			return true
		}
	}
	return false
}

var overlapping sync.Map // by table, since visiting one takes a while

func overlaps(a, b *unicode.RangeTable) bool {
	if known, done := overlapping.Load(a); done {
		return known.(bool)
	}
	found := false
	rangetable.Visit(a, func(r rune) { found = found || unicode.Is(b, r) })
	overlapping.Store(a, found)
	return found
}

func evalPattern(f function.Function, d doubter) function.Function {
	return function.New(&function.Spec{Params: f.Params(), Type: f.ReturnTypeForValues, RefineResult: notNull, Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
		pattern, text := args[0].AsString(), args[1].AsString()
		if patternVersioned(pattern) || ((classInPattern.MatchString(pattern) || foldInPattern.MatchString(pattern)) && strings.ContainsFunc(text, classVersioned)) {
			return d(patternDoubt)
		}
		return f.Call(args)
	}})
}

// composing holds the characters that newer versions build out of two, and those
// among the two that are newer themselves: a rule can still join them.
var composing = sync.OnceValue(func() map[rune]bool {
	out := map[rune]bool{}
	rangetable.Visit(knownAssigned(), func(r rune) {
		if parts := norm.NFD.String(string(r)); !unicode.Is(engineAssigned(), r) && parts != string(r) {
			out[r] = true
			for _, part := range parts {
				if !unicode.Is(engineAssigned(), part) {
					out[part] = true
				}
			}
		}
	})
	return out
})

// textComposesLater reports such a character. Text is normalized when it is read or
// joined, so comparing it depends on the version.
func textComposesLater(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return r >= utf8.RuneSelf && composing()[r] })
}

func composesLater(expr hclsyntax.Expression) bool {
	return containsNode(expr, func(n hclsyntax.Node) bool {
		literal, ok := n.(*hclsyntax.LiteralValueExpr)
		return ok && holdsVersionedText(literal.Val)
	})
}

func holdsVersionedText(v cty.Value) bool { return anyText(v, textComposesLater) }

// anyText applies a test to each text inside a value, including map keys.
func anyText(v cty.Value, test func(string) bool) bool {
	switch {
	case v == cty.NilVal || !v.IsKnown() || v.IsNull():
		return false
	case v.Type() == cty.String:
		return test(v.AsString())
	case v.CanIterateElements():
		for it := v.ElementIterator(); it.Next(); {
			k, item := it.Element()
			if anyText(k, test) || anyText(item, test) {
				return true
			}
		}
	}
	return false
}
