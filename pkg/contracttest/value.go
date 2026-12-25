package contracttest

import (
	"bytes"
	"cmp"
	"encoding"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Excoriate/tftest/pkg/contract"
	"github.com/zclconf/go-cty/cty"
	ctyjson "github.com/zclconf/go-cty/cty/json"
)

var (
	jsonMarshaler = reflect.TypeFor[json.Marshaler]()
	textMarshaler = reflect.TypeFor[encoding.TextMarshaler]()
)

// toValue converts through encoding/json. Its errors name types and fields only:
// the errors of encoding/json and of custom marshalers can quote the value.
func toValue(value any) (cty.Value, error) {
	fail := func(why string) (cty.Value, error) {
		return cty.NilVal, fmt.Errorf("cannot convert a Go value of type %T: %s", value, why)
	}
	data, err := json.Marshal(value)
	if err != nil {
		var badType *json.UnsupportedTypeError
		var badValue *json.UnsupportedValueError
		switch {
		case errors.As(err, &badType):
			return fail(badType.Type.String() + " has no Terraform equivalent")
		case errors.As(err, &badValue):
			return fail("it holds a cycle or a number that is not finite")
		default:
			return fail("its JSON encoding failed")
		}
	}
	// json.Marshal succeeded, so what it reads has no cycles, and the walk stops at
	// a field it does not read.
	if why := lossy(reflect.ValueOf(value)); why != "" {
		return fail(why)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber() // as written
	if why := changedByCty(dec); why != "" {
		return fail(why)
	}
	var converted ctyjson.SimpleJSONValue
	if converted.UnmarshalJSON(data) != nil {
		return fail("its JSON encoding is not a Terraform value")
	}
	return converted.Value, nil
}

// changedByCty reads one JSON value and says what cty would lose of it. It
// normalizes the names of an object, and which of two equal ones stays is left to
// chance. A number too close to zero becomes zero.
func changedByCty(dec *json.Decoder) string {
	open, _ := dec.Token()
	if n, ok := open.(json.Number); ok && contract.NumberVanishes(n.String()) {
		return "it holds a number that is too small to tell from zero"
	}
	if open != json.Delim('{') && open != json.Delim('[') {
		return ""
	}
	names := map[string]bool{}
	for dec.More() {
		if open == json.Delim('{') {
			key, _ := dec.Token()
			name := cty.NormalizeString(key.(string))
			if names[name] {
				return "it holds two names that are the same text after Unicode normalization"
			}
			names[name] = true
		}
		if why := changedByCty(dec); why != "" {
			return why
		}
	}
	_, _ = dec.Token()
	return ""
}

// lossy reports what encoding/json would drop or rewrite without an error. An
// object attribute lost that way takes its default, and the case tests nothing.
func lossy(v reflect.Value) string {
	if !v.IsValid() || marshalsItself(v) {
		return ""
	}
	switch v.Kind() {
	case reflect.String:
		if !utf8.ValidString(v.String()) {
			return "it holds a string that is not valid UTF-8"
		}
	case reflect.Pointer, reflect.Interface:
		return lossy(v.Elem())
	case reflect.Slice, reflect.Array:
		if v.Kind() == reflect.Slice && v.Type().Elem().Kind() == reflect.Uint8 {
			return v.Type().String() + " is ambiguous; use a string or a slice of int"
		}
		for i := range v.Len() {
			if why := lossy(v.Index(i)); why != "" {
				return why
			}
		}
	case reflect.Map:
		first := "" // in text order: a Go map has none
		for it := v.MapRange(); it.Next(); {
			why := cmp.Or(lossy(it.Key()), lossy(it.Value()))
			if first == "" || why != "" && why < first {
				first = why
			}
		}
		return first
	case reflect.Struct:
		return lossyStruct(v)
	}
	return ""
}

func lossyStruct(v reflect.Value) string {
	encoded, err := attributes(v)
	if err != nil {
		return "its JSON encoding failed"
	}
	for _, f := range jsonFields(v.Type()) {
		value, err := v.FieldByIndexErr(f.Index)
		if err != nil {
			continue // in a nil embedded pointer, so there is no such field
		}
		if why := f.lossy(value, encoded); why != "" {
			return why
		}
	}
	return ""
}

// jsonField is a field of a struct or of one embedded in it.
type jsonField struct {
	reflect.StructField // with the index from the outer struct
	owner               reflect.Type
	json                string // the name encoding/json gives it
	tagged              bool   // the name comes from the tag
	hidden              bool   // another field takes the name
	repeated            bool   // an embedded struct whose type was already read
}

func (f jsonField) lossy(value reflect.Value, encoded map[string]json.RawMessage) string {
	where := "field " + f.Name + " of " + f.owner.String()
	written, options, _ := strings.Cut(f.Tag.Get("json"), ",")
	_, kept := encoded[f.json]
	switch {
	case f.repeated:
		if isNil(value) {
			return ""
		}
		return where + " is left out; encoding/json reads the fields of " + f.Type.String() + " elsewhere in the same struct"
	case !f.IsExported():
		return where + " is unexported"
	case written == "":
		return where + " needs a json tag with its Terraform attribute name"
	case f.hidden || written != f.json:
		return where + " is left out; its json tag is invalid or another field has the same name"
	case !kept && !isNil(value) && strings.Contains(options, "omit"):
		return where + " is zero or empty and its json tag leaves it out, so the module would use its default; use a pointer, or remove omitempty or omitzero"
	case !kept && !isNil(value):
		return where + " is left out"
	}
	return lossy(value)
}

// jsonFields returns the fields in source order. It finds them as encoding/json
// does: level by level, with the fields inside an embedded struct type read once.
func jsonFields(root reflect.Type) []jsonField {
	type level struct {
		of      reflect.Type
		index   []int
		descend bool
	}
	var fields []jsonField
	seen := map[reflect.Type]bool{root: true}
	for queue := []level{{root, nil, true}}; len(queue) > 0; queue = queue[1:] {
		at := queue[0]
		for i := range at.of.NumField() {
			f := jsonField{StructField: at.of.Field(i), owner: at.of}
			if f.Tag.Get("json") == "-" {
				continue
			}
			f.Index = append(slices.Clone(at.index), i)
			f.json, f.tagged = jsonName(f.StructField)
			if f.Anonymous && !f.tagged && isStruct(f.Type) {
				inner := f.Type
				if inner.Kind() == reflect.Pointer {
					inner = inner.Elem()
				}
				if at.descend {
					queue = append(queue, level{inner, f.Index, !seen[inner]})
					seen[inner] = true
					continue
				}
				f.repeated = true
			}
			fields = append(fields, f)
		}
	}
	for i := range fields {
		fields[i].hidden = slices.ContainsFunc(fields, fields[i].hiddenBy)
	}
	slices.SortFunc(fields, func(a, b jsonField) int { return slices.Compare(a.Index, b.Index) })
	return fields
}

// hiddenBy follows the conflict rule of encoding/json: the least nested field wins,
// then one named by its tag. Of two that are equal in both, neither is written.
func (f jsonField) hiddenBy(g jsonField) bool {
	written := (g.IsExported() || g.Anonymous && isStruct(g.Type)) && !g.repeated
	if f.json != g.json || !written || slices.Equal(f.Index, g.Index) {
		return false
	}
	if len(f.Index) != len(g.Index) {
		return len(g.Index) < len(f.Index)
	}
	return g.tagged || !f.tagged
}

// jsonName asks encoding/json which name a field gets, as its rules for a valid tag
// differ between versions. It asks for two Go names: a name from the tag stays the
// same, and any other follows the Go name.
func jsonName(f reflect.StructField) (name string, tagged bool) {
	ask := func(goName string) string {
		probe := reflect.New(reflect.StructOf([]reflect.StructField{{Name: goName, Type: reflect.TypeFor[bool](), Tag: f.Tag}})).Elem()
		probe.Field(0).SetBool(true)
		names, err := attributes(probe)
		if err != nil || len(names) != 1 {
			return goName
		}
		return slices.Collect(maps.Keys(names))[0]
	}
	if name = ask("A"); name == ask("B") {
		return name, true
	}
	return f.Name, false
}

// attributes returns the names encoding/json writes for a struct. Asking it is
// safer than repeating its rules for omitempty, omitzero, IsZero and hidden names.
func attributes(v reflect.Value) (map[string]json.RawMessage, error) {
	if v.CanAddr() {
		v = v.Addr() // so that methods on the pointer count, as they did for the value
	}
	data, err := json.Marshal(v.Interface())
	if err != nil {
		return nil, err
	}
	var names map[string]json.RawMessage
	err = json.Unmarshal(data, &names)
	return names, err
}

func isNil(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice:
		return v.IsNil()
	}
	return false
}

func isStruct(t reflect.Type) bool {
	return t.Kind() == reflect.Struct || t.Kind() == reflect.Pointer && t.Elem().Kind() == reflect.Struct
}

func marshalsItself(v reflect.Value) bool {
	t := v.Type()
	if t.Kind() == reflect.Interface {
		return false
	}
	if v.CanAddr() {
		t = reflect.PointerTo(t)
	}
	return t.Implements(jsonMarshaler) || t.Implements(textMarshaler)
}
