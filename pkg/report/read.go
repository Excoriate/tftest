package report

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2"
)

// The document mirrors what Write emits as json. Pointers tell an absent field
// from a zero one.
type document struct {
	Results *[]entry `json:"results"`
	Counts  counts   `json:"counts"` // recomputed by Write, never trusted
}
type entry struct {
	Status  *diagnostic.Status `json:"status"`
	Code    *string            `json:"code"`
	Subject *string            `json:"subject"`
	Message *string            `json:"message"`
	Range   place              `json:"range"`
}

// place may be absent: a tool that adds results often has no source location. A
// location that is there, even as null, must be complete.
type place struct {
	given bool
	span
}

func (p *place) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	if dec.PeekKind() == jsontext.KindNull {
		return errors.New("null range")
	}
	p.given = true
	return json.UnmarshalDecode(dec, &p.span)
}

type span struct {
	Filename   *string
	Start, End *position
}
type position struct{ Line, Column, Byte *int }

// Read decodes a report written by Write in the json format. It accepts nothing
// it does not fully understand: a dropped or misread failure would become a pass.
// An empty result list is valid and means no evidence, not success. Errors name
// the place in the document and never quote its values.
func Read(r io.Reader) ([]diagnostic.Result, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, errors.New("cannot read the report")
	}
	var doc document
	if err := json.Unmarshal(data, &doc, json.RejectUnknownMembers(true)); err != nil {
		return nil, decodeError(err)
	}
	if doc.Results == nil {
		return nil, errors.New(`invalid report: missing "results"`)
	}
	results := make([]diagnostic.Result, 0, len(*doc.Results))
	for i, e := range *doc.Results {
		result, err := e.result()
		if err != nil {
			return nil, fmt.Errorf("invalid report: /results/%d: %w", i, err)
		}
		results = append(results, result)
	}
	return results, nil
}

func decodeError(err error) error {
	if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
		return errors.New("invalid report: the JSON document is empty or cut short")
	}
	var semantic *json.SemanticError
	if errors.As(err, &semantic) {
		reason := "unexpected type"
		if errors.Is(err, json.ErrUnknownName) {
			reason = "unknown field"
		}
		return fmt.Errorf("invalid report: %s at %q", reason, string(semantic.JSONPointer))
	}
	reason := "malformed JSON or data after the document"
	if errors.Is(err, jsontext.ErrDuplicateName) {
		reason = "duplicate field"
	}
	var syntax *jsontext.SyntacticError
	if errors.As(err, &syntax) {
		return fmt.Errorf("invalid report: %s near byte %d", reason, syntax.ByteOffset)
	}
	return errors.New("invalid report: " + reason)
}

func (e entry) result() (diagnostic.Result, error) {
	var none diagnostic.Result
	switch {
	case e.Status == nil:
		return none, missing("status")
	case e.Code == nil:
		return none, missing("code")
	case e.Subject == nil:
		return none, missing("subject")
	case e.Message == nil:
		return none, missing("message")
	case e.Range.given && e.Range.Filename == nil:
		return none, missing("range/Filename")
	}
	switch *e.Status {
	case diagnostic.Pass, diagnostic.Fail, diagnostic.Error, diagnostic.Unknown:
	default:
		return none, errors.New("status must be PASS, FAIL, ERROR or UNKNOWN")
	}
	at := hcl.Range{}
	if e.Range.given {
		at.Filename = *e.Range.Filename
	}
	// A control character could forge a line or drive a terminal. Invisible format
	// characters are legal in a file name, so Write emits them in json and Read
	// takes them back; output for people replaces them.
	for _, s := range []string{*e.Code, *e.Subject, *e.Message, at.Filename} {
		if strings.ContainsFunc(s, unicode.IsControl) {
			return none, errors.New("control characters are not allowed")
		}
	}
	if e.Range.given {
		var err error
		if at.Start, err = e.Range.Start.pos("range/Start"); err != nil {
			return none, err
		}
		if at.End, err = e.Range.End.pos("range/End"); err != nil {
			return none, err
		}
	}
	return diagnostic.New(*e.Status, *e.Code, *e.Subject, *e.Message, at), nil
}

func (p *position) pos(name string) (hcl.Pos, error) {
	switch {
	case p == nil:
		return hcl.Pos{}, missing(name)
	case p.Line == nil:
		return hcl.Pos{}, missing(name + "/Line")
	case p.Column == nil:
		return hcl.Pos{}, missing(name + "/Column")
	case p.Byte == nil:
		return hcl.Pos{}, missing(name + "/Byte")
	case *p.Line < 0 || *p.Column < 0 || *p.Byte < 0:
		return hcl.Pos{}, fmt.Errorf("%s must not be negative", name)
	}
	return hcl.Pos{Line: *p.Line, Column: *p.Column, Byte: *p.Byte}, nil
}

func missing(name string) error { return fmt.Errorf("missing %q", name) }
