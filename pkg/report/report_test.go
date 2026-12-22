package report_test

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/Excoriate/tftest/pkg/report"
	"github.com/hashicorp/hcl/v2"
)

func samples() []diagnostic.Result {
	return []diagnostic.Result{
		{Status: diagnostic.Pass, Code: "ok", Subject: "good", Message: "fine"},
		{Status: diagnostic.Fail, Code: "bad", Subject: "a & b", Message: "<failed>", Range: hcl.Range{Filename: "dir/a b#c.tf", Start: hcl.Pos{Line: 3, Column: 4}}},
		{Status: diagnostic.Error, Code: "broken", Subject: "x", Message: "error"},
		{Status: diagnostic.Unknown, Code: "uncertain", Subject: "y", Message: "not evaluated"},
	}
}
func render(t *testing.T, format string, rs []diagnostic.Result) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := report.Write(&b, format, rs); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
func TestText(t *testing.T) {
	s := string(render(t, "text", samples()))
	for _, v := range []string{"PASS ok good: fine", "FAIL bad a & b: <failed> (dir/a b#c.tf:3:4)", "UNKNOWN uncertain y: not evaluated", "4 total, 1 passed, 1 failed, 1 error, 1 unknown"} {
		if !strings.Contains(s, v) {
			t.Errorf("missing %q in %s", v, s)
		}
	}
	if !strings.Contains(string(render(t, "text", nil)), "outcome unknown") {
		t.Fatal("empty report claims completion")
	}
}
func TestJSON(t *testing.T) {
	var v struct {
		Results []diagnostic.Result                             `json:"results"`
		Counts  struct{ Total, Pass, Fail, Error, Unknown int } `json:"counts"`
	}
	if err := json.Unmarshal(render(t, "json", samples()), &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Results) != 4 || v.Results[3].Status != diagnostic.Unknown || v.Counts.Total != 4 || v.Counts.Pass != 1 || v.Counts.Fail != 1 || v.Counts.Error != 1 || v.Counts.Unknown != 1 {
		t.Fatalf("bad report: %+v", v)
	}
	if err := json.Unmarshal(render(t, "json", nil), &v); err != nil || v.Results == nil || v.Counts.Total != 0 {
		t.Fatalf("bad empty: %+v, %v", v, err)
	}
}
func TestJUnit(t *testing.T) {
	var s struct {
		Tests    int `xml:"tests,attr"`
		Failures int `xml:"failures,attr"`
		Errors   int `xml:"errors,attr"`
		Skipped  int `xml:"skipped,attr"`
		Cases    []struct {
			Name    string `xml:"name,attr"`
			Failure *struct {
				Message string `xml:"message,attr"`
			} `xml:"failure"`
			Error   *struct{} `xml:"error"`
			Skipped *struct {
				Type string `xml:"type,attr"`
			} `xml:"skipped"`
		} `xml:"testcase"`
	}
	if err := xml.Unmarshal(render(t, "junit", samples()), &s); err != nil {
		t.Fatal(err)
	}
	if s.Tests != 4 || s.Failures != 1 || s.Errors != 1 || s.Skipped != 1 || len(s.Cases) != 4 || s.Cases[0].Failure != nil || s.Cases[1].Name != "a & b" || s.Cases[1].Failure == nil || s.Cases[1].Failure.Message != "<failed>" || s.Cases[2].Error == nil || s.Cases[3].Skipped == nil || s.Cases[3].Skipped.Type != "UNKNOWN" {
		t.Fatalf("bad junit: %+v", s)
	}
	var empty struct {
		Tests int `xml:"tests,attr"`
	}
	if err := xml.Unmarshal(render(t, "junit", nil), &empty); err != nil || empty.Tests != 0 {
		t.Fatal("bad empty junit", err)
	}
}
func TestSARIF(t *testing.T) {
	var s struct {
		Version string `json:"version"`
		Runs    []struct {
			Invocations []struct {
				OK bool `json:"executionSuccessful"`
			} `json:"invocations"`
			Results []struct {
				Rule       string            `json:"ruleId"`
				Level      string            `json:"level"`
				Properties map[string]string `json:"properties"`
				Locations  []struct {
					Physical struct {
						Artifact struct {
							URI string `json:"uri"`
						} `json:"artifactLocation"`
						Region struct {
							Line, Column int `json:"-"`
							StartLine    int `json:"startLine"`
							StartColumn  int `json:"startColumn"`
						} `json:"region"`
					} `json:"physicalLocation"`
				} `json:"locations"`
			} `json:"results"`
		} `json:"runs"`
	}
	if err := json.Unmarshal(render(t, "sarif", samples()), &s); err != nil {
		t.Fatal(err)
	}
	if s.Version != "2.1.0" || len(s.Runs) != 1 || len(s.Runs[0].Results) != 3 || s.Runs[0].Invocations[0].OK {
		t.Fatalf("bad sarif: %+v", s)
	}
	r := s.Runs[0].Results
	if r[0].Rule != "bad" || r[0].Level != "error" || len(r[0].Locations) != 1 || r[0].Locations[0].Physical.Artifact.URI != "dir/a%20b%23c.tf" || r[0].Locations[0].Physical.Region.StartLine != 3 || r[0].Locations[0].Physical.Region.StartColumn != 4 || len(r[1].Locations) != 0 || r[2].Properties["status"] != "UNKNOWN" || r[2].Level != "note" {
		t.Fatalf("bad results: %+v", r)
	}
	if err := json.Unmarshal(render(t, "sarif", nil), &s); err != nil || s.Runs[0].Invocations[0].OK || len(s.Runs[0].Results) != 0 {
		t.Fatal("bad empty sarif", err)
	}
}

type badWriter struct{ short bool }

func (w badWriter) Write(p []byte) (int, error) {
	if w.short {
		return 0, nil
	}
	return 0, io.ErrClosedPipe
}
func TestErrors(t *testing.T) {
	for _, f := range []string{"text", "json", "junit", "sarif"} {
		if err := report.Write(badWriter{}, f, samples()); !errors.Is(err, io.ErrClosedPipe) {
			t.Errorf("%s: %v", f, err)
		}
		if err := report.Write(badWriter{true}, f, samples()); !errors.Is(err, io.ErrShortWrite) {
			t.Errorf("%s short: %v", f, err)
		}
	}
	var b bytes.Buffer
	if report.Write(&b, "invalid", samples()) == nil || b.Len() != 0 {
		t.Fatal("unsupported format accepted or wrote output")
	}
}
