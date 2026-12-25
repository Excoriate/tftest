package native

import (
	"errors"
	"fmt"

	"github.com/Excoriate/tftest/pkg/contract"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/hashicorp/hcl/v2/hclwrite"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
)

// doubt is a value that an engine reads with another type than the case has. HCL
// has literals for tuples and objects, not for lists, sets, maps or a null of a type,
// and OpenTofu 1.9 accepts no function such as toset in a variables block. The
// declared type of the variable usually makes both the same.
type doubt struct {
	index       int // of the case, from 1
	name        string
	value, sent cty.Value
}

func (d doubt) refusal() error {
	return fmt.Errorf("case %d: a test file has no literal for the type of %s; use a tuple, an object or an untyped null, as a suite file does", d.index, d.name)
}

// settle refuses the first doubt that the types declared in m leave open.
func settle(m *contract.Module, doubts []doubt) error {
	for _, d := range doubts {
		if declared := m.Variables[d.name]; declared == nil || !sameOnce(declared.Type, d.value, d.sent) {
			return d.refusal()
		}
	}
	return nil
}

// sameOnce reports whether two values are the same once they have the type.
func sameOnce(ty cty.Type, a, b cty.Value) bool {
	x, errA := convert.Convert(a, ty)
	y, errB := convert.Convert(b, ty)
	if errA != nil || errB != nil {
		return errA != nil && errB != nil // refused either way
	}
	return x.RawEquals(y)
}

var (
	errUnsupported = errors.New("unsupported value")
	errChanged     = errors.New("a value that HCL changes, such as a number made from a float64")
)

// valueTokens writes a value and returns what an engine reads back from that. The
// two differ at most in their types.
func valueTokens(v cty.Value) (tokens hclwrite.Tokens, sent cty.Value, err error) {
	defer func() {
		if recover() != nil { // a type that HCL does not have
			tokens, sent, err = nil, cty.NilVal, errUnsupported
		}
	}()
	if v == cty.NilVal || !v.IsWhollyKnown() || v.ContainsMarked() {
		return nil, cty.NilVal, errUnsupported
	}
	exact, err := cty.Transform(v, wholeDigits)
	if err != nil {
		return nil, cty.NilVal, errUnsupported
	}
	tokens = quoteForKeys(hclwrite.TokensForValue(exact))
	expr, diags := hclsyntax.ParseExpression(tokens.Bytes(), "", hcl.InitialPos)
	if diags.HasErrors() {
		return nil, cty.NilVal, errUnsupported
	}
	if sent, diags = expr.Value(nil); diags.HasErrors() {
		return nil, cty.NilVal, errUnsupported
	}
	if !contract.SameValue(v, sent) {
		return nil, cty.NilVal, errChanged
	}
	return tokens, sent, nil
}

// wholeDigits gives a whole number the precision that HCL reads. Of one made from a
// float64, hclwrite would write only the first 17 digits. It refuses numbers far
// outside what a suite can hold: writing all their digits can take minutes.
func wholeDigits(_ cty.Path, v cty.Value) (cty.Value, error) {
	if v.Type() != cty.Number || v.IsNull() {
		return v, nil
	}
	if size := v.AsBigFloat().MantExp(nil); size > 1<<14 || size < -1<<14 {
		return v, errUnsupported
	}
	if !v.AsBigFloat().IsInt() {
		return v, nil
	}
	return cty.ParseNumberVal(v.AsBigFloat().Text('f', 0))
}
