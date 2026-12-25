package contracttest

import (
	"testing"
	"unicode/utf8"

	"github.com/Excoriate/tftest/pkg/contract"
	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/zclconf/go-cty/cty"
)

// FuzzString looks for a string on which the module and allowed disagree.
// Write allowed from what the consumer of the value accepts, not from the
// module's own validation. It receives the string as Terraform would hold it,
// in Unicode normalization form NFC.
//
// Plain go test checks only the seeds, or the empty string when there are none.
// With -fuzz, Go saves the input that failed under testdata/fuzz; the failure
// itself does not show it. An undecided answer is a failure.
//
// Add -fuzzminimizetime 1x. Without it Go can spend most of the run shrinking
// inputs that did not fail, reporting 0 execs/sec while it searches nothing.
func FuzzString(f *testing.F, m *contract.Module, variable string, allowed func(string) bool, seeds ...string) {
	f.Helper()
	at := callerPosition(1)
	if m == nil || allowed == nil {
		f.Fatal("FuzzString needs a module and an independent rule")
	}
	if len(seeds) == 0 {
		seeds = []string{""}
	}
	for _, seed := range seeds {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		if !utf8.ValidString(raw) {
			t.Skip("Terraform strings are valid UTF-8")
		}
		text := cty.NormalizeString(raw)
		result, where := evaluate(m, contract.Case{Variable: variable, Value: cty.StringVal(text), Accept: true})
		accepts := result.Status == diagnostic.Pass
		switch {
		case !accepts && result.Status != diagnostic.Fail:
			at.log(t, describe(result, where))
		case accepts == allowed(text):
			return
		case accepts:
			at.log(t, variable+": the module accepts a value the independent rule rejects"+source(where))
		default:
			at.log(t, variable+": the module rejects a value the independent rule accepts"+source(where))
		}
		t.FailNow()
	})
}
