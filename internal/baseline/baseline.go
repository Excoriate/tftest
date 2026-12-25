// Package baseline records failures a team already knows about, so that a check
// can be adopted before all of them are fixed.
package baseline

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	strict "encoding/json/v2" // refuses a field given twice, as pkg/report does
	"errors"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
)

const version = 1

// Entry is one recorded failure. The readable fields let a person review the
// file; the fingerprint also covers what they do not show.
type Entry struct {
	Command     string `json:"command"`
	Path        string `json:"path"` // suite or module, relative to the baseline file
	Code        string `json:"code"`
	Subject     string `json:"subject"`
	Fingerprint string `json:"fingerprint"`
}

type document struct {
	Version  int      `json:"version"`
	Failures *[]Entry `json:"failures"`
}

// NewEntry fingerprints a failure. Evidence is whatever else tells it from a
// failure with the same subject. It can hold case values, so only its digest is
// stored. A digest of a short value can be guessed: keep the file with the suite.
func NewEntry(command, path, code, subject string, evidence ...string) Entry {
	// JSON keeps the parts apart: "a"+"bc" must not equal "ab"+"c".
	parts, _ := json.Marshal(append([]string{command, path, code, subject}, evidence...))
	sum := sha256.Sum256(parts)
	return Entry{command, path, code, subject, hex.EncodeToString(sum[:])}
}

var errInvalid = errors.New("not a TFTest baseline")

// Parse accepts only what Encode writes: a misread entry could hide a failure.
func Parse(data []byte) ([]Entry, error) {
	var doc document
	if err := strict.Unmarshal(data, &doc, strict.RejectUnknownMembers(true)); err != nil || doc.Version != version || doc.Failures == nil {
		return nil, errInvalid
	}
	for _, e := range *doc.Failures {
		if e.Command == "" || e.Path == "" || e.Code == "" || e.Subject == "" || len(e.Fingerprint) != hex.EncodedLen(sha256.Size) {
			return nil, errInvalid
		}
	}
	return *doc.Failures, nil
}

// Encode sorts the entries so that a change to the file reads well in review.
func Encode(entries []Entry) ([]byte, error) {
	sorted := append([]Entry{}, entries...)
	slices.SortFunc(sorted, func(a, b Entry) int {
		return cmp.Or(
			cmp.Compare(a.Path, b.Path), cmp.Compare(a.Command, b.Command), cmp.Compare(a.Subject, b.Subject),
			cmp.Compare(a.Code, b.Code), cmp.Compare(a.Fingerprint, b.Fingerprint),
		)
	})
	data, err := json.MarshalIndent(document{version, &sorted}, "", "  ")
	return append(data, '\n'), err
}

// Source returns the trimmed line a failure points at. Every rule starts with
// the same line, "validation {", so inside a rule the whole condition is added:
// otherwise a new rule in an old position would look already known.
func Source(src []byte, at hcl.Range) (string, bool) {
	lines := bytes.Split(src, []byte{'\n'})
	if at.Start.Line < 1 || at.Start.Line > len(lines) {
		return "", false
	}
	text := string(bytes.TrimSpace(lines[at.Start.Line-1]))
	if text == "" {
		return "", false
	}
	file, _ := hclsyntax.ParseConfig(src, at.Filename, hcl.InitialPos)
	if file == nil {
		return text, true
	}
	body, ok := file.Body.(*hclsyntax.Body)
	if !ok {
		return text, true
	}
	for _, variable := range body.Blocks {
		for _, rule := range variable.Body.Blocks {
			condition := rule.Body.Attributes["condition"]
			if rule.Type == "validation" && condition != nil && rule.Range().ContainsPos(at.Start) {
				text += "\n" + string(condition.Expr.Range().SliceBytes(src))
			}
		}
	}
	return strings.ReplaceAll(text, "\r\n", "\n"), true
}

// Default returns the default expression of the variable declared at a position.
func Default(src []byte, at hcl.Range) (string, bool) {
	file, diags := hclsyntax.ParseConfig(src, at.Filename, hcl.InitialPos)
	if diags.HasErrors() {
		return "", false
	}
	for _, b := range file.Body.(*hclsyntax.Body).Blocks {
		value := b.Body.Attributes["default"]
		if b.Type == "variable" && value != nil && b.Range().ContainsPos(at.Start) {
			return strings.ReplaceAll(string(value.Expr.Range().SliceBytes(src)), "\r\n", "\n"), true
		}
	}
	return "", false
}
