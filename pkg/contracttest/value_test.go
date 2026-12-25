package contracttest

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"math/rand/v2"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/zclconf/go-cty/cty"
)

type (
	inner struct {
		N int `json:"n"`
	}
	twin struct {
		N int `json:"n"`
	}
	extra struct {
		M int `json:"m"`
	}
	plain struct{ N int } // named N, not n
	named struct {
		Other int `json:"N"`
	}
	middle struct{ inner }
	left   struct{ middle }
	right  struct{ middle }
	loop   struct {
		*loop
		N int `json:"n"`
	}
	rawJSON string
)

func (r rawJSON) MarshalJSON() ([]byte, error) { return []byte(r), nil }

// A case would test other data than its Go value holds.
func TestToValueRefusesHiddenFields(t *testing.T) {
	ring := &loop{N: 1}
	ring.loop = ring
	const dropped = "is left out"
	for name, test := range map[string]struct {
		in   any
		want string
	}{
		"by an outer field": {struct {
			inner
			Size int `json:"n"`
		}{inner{0}, 1}, "field N of contracttest.inner " + dropped},
		"equal values": {struct {
			inner
			Size int `json:"n"`
		}{inner{1}, 1}, "field N of contracttest.inner " + dropped},
		"in an embedded pointer": {struct {
			*inner
			Size int `json:"n"`
		}{&inner{0}, 1}, "field N of contracttest.inner " + dropped},
		"a nil field": {struct {
			nilField
			Size int `json:"n"`
		}{Size: 1}, "field N of contracttest.nilField " + dropped},
		"two nil fields": {struct {
			middleNil
			middleNilTwin
		}{}, "field N of contracttest.nilField " + dropped},
		"by an omitted field": {struct {
			inner
			Size *int `json:"n,omitempty"`
		}{inner: inner{1}}, "field N of contracttest.inner " + dropped},
		"two levels down": {struct {
			middle
			Size int `json:"n"`
		}{Size: 1}, "field N of contracttest.inner " + dropped},
		"by its twin": {struct {
			middle
			middleTwin
		}{middle{inner{1}}, middleTwin{twin{1}}}, "field N of contracttest.inner " + dropped},
		"by the type of a nil twin": {struct {
			inner
			*twin
		}{inner: inner{1}}, "field N of contracttest.inner " + dropped},
		"by a tag at the same level": {struct {
			plain
			named
		}{plain{1}, named{2}}, "field N of contracttest.plain needs a json tag"},
		"the same type twice": {struct {
			left
			right
		}{}, dropped},
		"in a list":           {[]any{map[string]any{"a": outer{inner{0}, 1}}}, "field N of contracttest.inner " + dropped},
		"in a cycle":          {ring, "field loop of contracttest.loop is left out"},
		"same names in a map": {map[string]int{"\u00e9": 1, "e\u0301": 2}, "the same text after Unicode normalization"},
		"same names in a struct": {struct {
			A int `json:"K"`
			B int `json:"\u212a"`
		}{1, 2}, "the same text after Unicode normalization"},
		"same names deep down":           {[]any{map[string]any{"a": []any{map[string]int{"K": 1, "\u212a": 2}}}}, "the same text after Unicode normalization"},
		"same names after a huge number": {map[string]any{"a": new(big.Int).Exp(big.NewInt(10), big.NewInt(400), nil), "b": map[string]int{"\u00e9": 1, "e\u0301": 2}}, "the same text after Unicode normalization"},
		"same names in a marshaler":      {rawJSON(`{"a":1,"b":{"c":1,"c":2}}`), "the same text after Unicode normalization"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := toValue(test.in)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Errorf("got %#v, %v; want %q", got, err, test.want)
			}
		})
	}
}

type (
	nilField struct {
		N *int `json:"n"`
	}
	nilTwin struct {
		N *int `json:"n"`
	}
	// One level deeper, go vet does not see the conflicts these are for.
	middleTwin    struct{ twin }
	middleNil     struct{ nilField }
	middleNilTwin struct{ nilTwin }
)

type outer struct {
	inner
	Size int `json:"n"`
}

// No tag can look like the name of the field that asks encoding/json about it.
func TestToValueReadsEveryTag(t *testing.T) {
	names := []string{"NameOfTheGoField", "N", "n", "A", "B", "F", "X", "Untagged", "a-b", "a b", "é", "日本", "_", "1", "omitempty"}
	for c := '!'; c <= '~'; c++ {
		if c == ',' {
			continue // it ends the name
		}
		names = append(names, string(c), "A"+string(c), string(c)+"B")
	}
	kept := 0
	for _, name := range names {
		tag := "json:" + strconv.Quote(name+",omitempty")
		if name == "-" {
			tag = `json:"-,"`
		}
		for _, field := range []string{"N", "A", "B"} {
			v := reflect.New(reflect.StructOf([]reflect.StructField{{Name: field, Type: reflect.TypeFor[int](), Tag: reflect.StructTag(tag)}})).Elem()
			v.Field(0).SetInt(1)
			data, err := json.Marshal(v.Interface())
			if err != nil {
				t.Fatal(err)
			}
			want, err := json.Marshal(map[string]int{name: 1})
			if err != nil {
				t.Fatal(err)
			}
			// The tag counts if encoding/json writes the name in it.
			got, err := toValue(v.Interface())
			if written := string(data) == string(want); written != (err == nil) {
				t.Errorf("field %s, tag %s: JSON %s, %v", field, tag, data, err)
			} else if written {
				kept++
				if !got.RawEquals(cty.ObjectVal(map[string]cty.Value{name: cty.NumberIntVal(1)})) {
					t.Errorf("field %s, tag %s: %#v", field, tag, got)
				}
			}
		}
	}
	if kept < 700 {
		t.Errorf("only %d tags kept", kept)
	}
}

func TestToValueRefusesNumbersThatVanish(t *testing.T) {
	const want = "it holds a number that is too small to tell from zero"
	for _, in := range []any{json.Number("1e-1000000000"), []any{map[string]any{"a": json.Number("-0.01E-999999999")}}, rawJSON(`{"a":[1e-1000000000]}`)} {
		if got, err := toValue(in); err == nil || !strings.HasSuffix(err.Error(), want) || strings.Contains(err.Error(), "00") {
			t.Errorf("%v: %#v, %v", in, got, err)
		}
	}
	for _, in := range []any{0, -0.0, json.Number("0e-1000000000"), json.Number("0.000"), "1e-1000000000", math.SmallestNonzeroFloat64} {
		if _, err := toValue(in); err != nil {
			t.Errorf("%v: %v", in, err)
		}
	}
}

func TestToValueKeepsEmbeddedFields(t *testing.T) {
	number := func(n int64) cty.Value { return cty.NumberIntVal(n) }
	for name, test := range map[string]struct {
		in   any
		want map[string]cty.Value
	}{
		"nothing hidden": {struct {
			inner
			*extra
		}{inner{1}, &extra{2}}, map[string]cty.Value{"n": number(1), "m": number(2)}},
		"nil embedded pointer": {struct {
			*inner
			Size int `json:"n"`
		}{nil, 1}, map[string]cty.Value{"n": number(1)}},
		"a tag before a name": {struct {
			named
			*plain
		}{named: named{1}}, map[string]cty.Value{"N": number(1)}},
		"the same type in a nil pointer": {struct {
			left
			*right
		}{left: left{middle{inner{1}}}}, map[string]cty.Value{"n": number(1)}},
		"nil in itself": {loop{N: 1}, map[string]cty.Value{"n": number(1)}},
		"a name for the embedded struct": {struct {
			Inner inner `json:"i"`
			Size  int   `json:"n"`
		}{inner{1}, 2}, map[string]cty.Value{"i": cty.ObjectVal(map[string]cty.Value{"n": number(1)}), "n": number(2)}},
		"other case":            {map[string]int{"n": 1, "N": 2}, map[string]cty.Value{"n": number(1), "N": number(2)}},
		"number past a float64": {map[string]any{"n": new(big.Int).Exp(big.NewInt(10), big.NewInt(400), nil), "m": 1}, map[string]cty.Value{"n": cty.MustParseNumberVal("1e400"), "m": number(1)}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := toValue(test.in)
			if err != nil || !got.RawEquals(cty.ObjectVal(test.want)) {
				t.Errorf("got %#v, %v", got, err)
			}
		})
	}
}

// Which problem of a map is named must not depend on the order Go walks it in.
func TestToValueNamesOneProblem(t *testing.T) {
	in := map[string]any{}
	for i, v := range []any{struct{ A int }{}, struct{ B int }{}, struct{ C int }{}, []byte("x")} {
		in[fmt.Sprint(i)] = v
	}
	_, first := toValue(in)
	for range 50 {
		if _, err := toValue(in); err == nil || err.Error() != first.Error() {
			t.Fatalf("%v, then %v", first, err)
		}
	}
}

// The oracle is the output of encoding/json: a value is converted only if every
// number in it was written. Each number is different.
func TestToValueKeepsEveryNumberOrFails(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	counts := map[string]int{}
	for range 3000 {
		var types []reflect.Type
		for range 5 {
			types = append(types, randomStruct(r, types))
		}
		v := reflect.New(types[len(types)-1]).Elem()
		numbers, untagged := 0, false
		fill(r, v, &numbers, &untagged)
		data, err := json.Marshal(v.Interface())
		if err != nil {
			t.Fatal(err)
		}
		written := map[string]int{}
		if err := json.Unmarshal(data, &written); err != nil {
			t.Fatal(err)
		}
		_, err = toValue(v.Interface())
		lost := len(written) < numbers
		counts[fmt.Sprint("lost ", lost, ", untagged ", untagged)]++
		if (err != nil) != (lost || untagged) {
			t.Fatalf("%d numbers, untagged %v, JSON %s: %v\n%s", numbers, untagged, data, err, v.Type())
		}
	}
	for _, kind := range []string{"lost false, untagged false", "lost true, untagged false", "lost false, untagged true"} {
		if counts[kind] < 100 {
			t.Errorf("only %d of kind %q: %v", counts[kind], kind, counts)
		}
	}
}

// randomStruct embeds some of the types. Tags often repeat a name, also the one that
// a field without a tag gets.
func randomStruct(r *rand.Rand, types []reflect.Type) reflect.Type {
	var fields []reflect.StructField
	for i := range 1 + r.IntN(2) {
		f := reflect.StructField{Name: string(rune('A' + i)), Type: reflect.TypeFor[int]()}
		if r.IntN(12) > 0 {
			f.Tag = reflect.StructTag(fmt.Sprintf(`json:"%c"`, "ABCDEFGH"[r.IntN(8)]))
		}
		fields = append(fields, f)
	}
	for i := range min(r.IntN(3), len(types)) {
		f := reflect.StructField{Name: fmt.Sprint("E", i), Type: types[r.IntN(len(types))], Anonymous: true}
		if r.IntN(3) == 0 {
			f.Type = reflect.PointerTo(f.Type)
		}
		fields = append(fields, f)
	}
	r.Shuffle(len(fields), func(i, j int) { fields[i], fields[j] = fields[j], fields[i] })
	return reflect.StructOf(fields)
}

func fill(r *rand.Rand, v reflect.Value, numbers *int, untagged *bool) {
	for f, value := range v.Fields() {
		switch {
		case f.Type.Kind() == reflect.Int:
			*numbers++
			value.SetInt(int64(*numbers))
			*untagged = *untagged || f.Tag == ""
		case f.Type.Kind() == reflect.Struct:
			fill(r, value, numbers, untagged)
		case r.IntN(4) > 0:
			value.Set(reflect.New(f.Type.Elem()))
			fill(r, value.Elem(), numbers, untagged)
		}
	}
}
