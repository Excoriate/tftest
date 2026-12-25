// Package report renders diagnostic observations for people and tools.
package report

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/url"
	"strings"

	"github.com/Excoriate/tftest/internal/terminal"
	"github.com/Excoriate/tftest/pkg/diagnostic"
)

type counts struct {
	Total   int `json:"total"`
	Pass    int `json:"pass"`
	Fail    int `json:"fail"`
	Error   int `json:"error"`
	Unknown int `json:"unknown"`
}

func count(rs []diagnostic.Result) counts {
	c := counts{Total: len(rs)}
	for _, r := range rs {
		switch r.Status {
		case diagnostic.Pass:
			c.Pass++
		case diagnostic.Fail:
			c.Fail++
		case diagnostic.Error:
			c.Error++
		default:
			c.Unknown++
		}
	}
	return c
}

// Write emits results in input order. Unknown or absent evidence is never a pass.
// Text is for people: one line for each result, with control and invisible format
// characters replaced. The other formats keep every name as it is.
func Write(w io.Writer, format string, results []diagnostic.Result) error {
	var b bytes.Buffer
	c := count(results)
	switch format {
	case "text":
		for _, r := range results {
			line := fmt.Sprintf("%s %s %s: %s", r.Status, r.Code, r.Subject, r.Message)
			if r.Range.Filename != "" && r.Range.Start.Line > 0 && r.Range.Start.Column > 0 {
				line += fmt.Sprintf(" (%s:%d:%d)", r.Range.Filename, r.Range.Start.Line, r.Range.Start.Column)
			}
			b.WriteString(terminal.Clean(line) + "\n")
		}
		noun := "errors"
		if c.Error == 1 {
			noun = "error"
		}
		fmt.Fprintf(&b, "Summary: %d total, %d passed, %d failed, %d %s, %d unknown\n", c.Total, c.Pass, c.Fail, c.Error, noun, c.Unknown)
		if c.Total == 0 {
			b.WriteString("No results; outcome unknown.\n")
		}
	case "json":
		if results == nil {
			results = []diagnostic.Result{}
		}
		if err := json.NewEncoder(&b).Encode(struct {
			Results []diagnostic.Result `json:"results"`
			Counts  counts              `json:"counts"`
		}{results, c}); err != nil {
			return err
		}
	case "junit":
		s := suite{Name: "tftest", Tests: c.Total, Failures: c.Fail, Errors: c.Error, Skipped: c.Unknown}
		for _, r := range results {
			t := testcase{Name: r.Subject, Classname: r.Code}
			d := &detail{Message: r.Message, Type: string(r.Status), Text: r.Message}
			switch r.Status {
			case diagnostic.Pass:
			case diagnostic.Fail:
				t.Failure = d
			case diagnostic.Error:
				t.Error = d
			default:
				d.Type = "UNKNOWN"
				t.Skipped = d
			}
			s.Cases = append(s.Cases, t)
		}
		b.WriteString(xml.Header)
		enc := xml.NewEncoder(&b)
		enc.Indent("", "  ")
		if err := enc.Encode(s); err != nil {
			return err
		}
		b.WriteByte('\n')
	case "sarif":
		if err := json.NewEncoder(&b).Encode(makeSARIF(results, c)); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unsupported report format %q", format)
	}
	n, err := w.Write(b.Bytes())
	if err != nil {
		return err
	}
	if n != b.Len() {
		return io.ErrShortWrite
	}
	return nil
}

type suite struct {
	XMLName  xml.Name   `xml:"testsuite"`
	Name     string     `xml:"name,attr"`
	Tests    int        `xml:"tests,attr"`
	Failures int        `xml:"failures,attr"`
	Errors   int        `xml:"errors,attr"`
	Skipped  int        `xml:"skipped,attr"`
	Cases    []testcase `xml:"testcase"`
}
type testcase struct {
	Name      string  `xml:"name,attr"`
	Classname string  `xml:"classname,attr"`
	Failure   *detail `xml:"failure,omitempty"`
	Error     *detail `xml:"error,omitempty"`
	Skipped   *detail `xml:"skipped,omitempty"`
}
type detail struct {
	Message string `xml:"message,attr"`
	Type    string `xml:"type,attr"`
	Text    string `xml:",chardata"`
}

type sarifMessage struct {
	Text string `json:"text"`
}
type sarifRegion struct {
	StartLine   int `json:"startLine"`
	StartColumn int `json:"startColumn"`
}
type sarifLocation struct {
	Physical struct {
		Artifact struct {
			URI string `json:"uri"`
		} `json:"artifactLocation"`
		Region sarifRegion `json:"region"`
	} `json:"physicalLocation"`
}
type sarifResult struct {
	RuleID     string            `json:"ruleId"`
	Level      string            `json:"level"`
	Message    sarifMessage      `json:"message"`
	Locations  []sarifLocation   `json:"locations,omitempty"`
	Properties map[string]string `json:"properties"`
}
type sarifRule struct {
	ID string `json:"id"`
}
type sarifRun struct {
	Tool struct {
		Driver struct {
			Name  string      `json:"name"`
			Rules []sarifRule `json:"rules"`
		} `json:"driver"`
	} `json:"tool"`
	Invocations []struct {
		ExecutionSuccessful bool `json:"executionSuccessful"`
	} `json:"invocations"`
	Results []sarifResult `json:"results"`
}
type sarifLog struct {
	Schema  string     `json:"$schema"`
	Version string     `json:"version"`
	Runs    []sarifRun `json:"runs"`
}

func makeSARIF(rs []diagnostic.Result, c counts) sarifLog {
	run := sarifRun{Results: []sarifResult{}}
	run.Tool.Driver.Name = "tftest"
	run.Tool.Driver.Rules = []sarifRule{}
	seen := map[string]bool{}
	run.Invocations = append(run.Invocations, struct {
		ExecutionSuccessful bool `json:"executionSuccessful"`
	}{c.Total > 0 && c.Error == 0 && c.Unknown == 0})
	for _, r := range rs {
		if r.Status == diagnostic.Pass {
			continue
		}
		id := r.Code
		if id == "" {
			id = "unknown"
		}
		if !seen[id] {
			seen[id] = true
			run.Tool.Driver.Rules = append(run.Tool.Driver.Rules, sarifRule{ID: id})
		}
		level := "error"
		status := string(r.Status)
		if r.Status != diagnostic.Fail && r.Status != diagnostic.Error {
			level = "note"
			status = "UNKNOWN"
		}
		msg := r.Message
		if r.Subject != "" {
			msg = r.Subject + ": " + msg
		}
		item := sarifResult{RuleID: id, Level: level, Message: sarifMessage{Text: msg}, Properties: map[string]string{"status": status}}
		if r.Range.Filename != "" && r.Range.Start.Line > 0 && r.Range.Start.Column > 0 {
			var l sarifLocation
			path := strings.ReplaceAll(r.Range.Filename, `\`, `/`)
			l.Physical.Artifact.URI = (&url.URL{Path: path}).String()
			l.Physical.Region = sarifRegion{r.Range.Start.Line, r.Range.Start.Column}
			item.Locations = []sarifLocation{l}
		}
		run.Results = append(run.Results, item)
	}
	return sarifLog{Schema: "https://json.schemastore.org/sarif-2.1.0.json", Version: "2.1.0", Runs: []sarifRun{run}}
}
