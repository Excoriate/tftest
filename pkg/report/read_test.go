package report_test

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/Excoriate/tftest/pkg/report"
)

const goodResult = `{"status":"PASS","code":"c","subject":"s","message":"m","range":{"Filename":"a.tf","Start":{"Line":1,"Column":2,"Byte":3},"End":{"Line":1,"Column":4,"Byte":5}}}`

func document(results ...string) string {
	return `{"results":[` + strings.Join(results, ",") + `],"counts":{}}`
}

func TestReadRoundTripsEveryFormat(t *testing.T) {
	for _, rs := range [][]diagnostic.Result{samples(), nil} {
		got, err := report.Read(bytes.NewReader(render(t, "json", rs)))
		if err != nil || diagnostic.ExitCode(got) != diagnostic.ExitCode(rs) {
			t.Fatalf("%v: %v", got, err)
		}
		for _, format := range []string{"text", "json", "junit", "sarif"} {
			if a, b := render(t, format, rs), render(t, format, got); !bytes.Equal(a, b) {
				t.Errorf("%s changed:\n%s\n%s", format, a, b)
			}
		}
	}
}

// Read takes back what Write emits, and text never shows such a character.
func TestInvisibleCharactersRoundTrip(t *testing.T) {
	for _, hidden := range []string{"\u202e", "\u200b", "\u2066", "\ufeff", "\u2028"} {
		rs := samples()
		rs[1].Code, rs[1].Subject, rs[1].Message, rs[1].Range.Filename = "c"+hidden, "s"+hidden, "m"+hidden, "f"+hidden
		got, err := report.Read(bytes.NewReader(render(t, "json", rs)))
		if err != nil || !slices.Equal(got, rs) {
			t.Fatalf("%q: got %v, %v", hidden, got, err)
		}
		if out := string(render(t, "text", got)); strings.Contains(out, hidden) || !strings.Contains(out, "FAIL c\uFFFD s\uFFFD: m\uFFFD (f\uFFFD:3:4)\n") {
			t.Errorf("%q: text %q", hidden, out)
		}
	}
}

// A Go caller can pass anything, so text output is safe on its own.
func TestTextIsOneCleanLinePerResult(t *testing.T) {
	rs := []diagnostic.Result{{Status: diagnostic.Fail, Code: "c", Subject: "s\nPASS x y: z", Message: "\x1b[2J"}}
	if out := string(render(t, "text", rs)); !strings.HasPrefix(out, "FAIL c s PASS x y: z: \uFFFD[2J\nSummary: 1 total") {
		t.Errorf("%q", out)
	}
}

func TestReadIgnoresCounts(t *testing.T) {
	fail := strings.Replace(goodResult, "PASS", "FAIL", 1)
	for _, counts := range []string{``, `,"counts":{}`, `,"counts":{"total":1,"pass":1,"fail":0}`, `,"counts":{"total":9,"pass":9,"fail":0,"error":-1,"unknown":0}`, `,"counts":null`} {
		rs, err := report.Read(strings.NewReader(`{"results":[` + fail + `]` + counts + `}`))
		if err != nil || diagnostic.ExitCode(rs) != 1 || !strings.Contains(string(render(t, "json", rs)), `"fail":1`) {
			t.Fatalf("%s: %v, %v", counts, rs, err)
		}
	}
}

func TestReadAcceptsAResultWithoutALocation(t *testing.T) {
	rs, err := report.Read(strings.NewReader(document(`{"status":"FAIL","code":"c","subject":"s","message":"m"}`, goodResult)))
	if err != nil || len(rs) != 2 || diagnostic.ExitCode(rs) != 1 || rs[1].Range.Filename != "a.tf" {
		t.Fatalf("got %v, %v", rs, err)
	}
	if got := string(render(t, "text", rs[:1])); !strings.HasPrefix(got, "FAIL c s: m\n") {
		t.Fatal(got)
	}
}

// Every row is one edit away from the document accepted first.
func TestReadRejectsWhatItDoesNotUnderstand(t *testing.T) {
	if rs, err := report.Read(strings.NewReader(document(goodResult))); err != nil || diagnostic.ExitCode(rs) != 0 {
		t.Fatalf("control: %v, %v", rs, err)
	}
	edit := func(old, repl string) string {
		if !strings.Contains(goodResult, old) {
			t.Fatalf("edit %q matches nothing", old)
		}
		return document(strings.Replace(goodResult, old, repl, 1))
	}
	for name, tc := range map[string]struct{ doc, want string }{
		"no bytes":            {"", "empty"},
		"only space":          {" \n", "empty"},
		"empty object":        {"{}", "results"},
		"null":                {"null", "results"},
		"null results":        {`{"results":null}`, "results"},
		"array":               {"[" + goodResult + "]", "type"},
		"text report":         {"PASS ok good: fine\n", "malformed"},
		"cut short":           {document(goodResult)[:90], "cut short"},
		"trailing document":   {document(goodResult) + document(goodResult), "after the document"},
		"trailing word":       {document(goodResult) + " x", "after the document"},
		"unknown top field":   {`{"results":[` + goodResult + `],"more":[]}`, "unknown field"},
		"unknown count":       {`{"results":[` + goodResult + `],"counts":{"total":1,"extra":1}}`, `unknown field at "/counts/extra"`},
		"capital count":       {`{"results":[` + goodResult + `],"counts":{"Total":1}}`, "unknown field"},
		"object as a count":   {`{"results":[` + goodResult + `],"counts":{"total":{"extra":1}}}`, "type"},
		"text as a count":     {`{"results":[` + goodResult + `],"counts":{"total":"1"}}`, "type"},
		"half a count":        {`{"results":[` + goodResult + `],"counts":{"total":1.5}}`, "type"},
		"duplicate count":     {`{"results":[` + goodResult + `],"counts":{"total":1,"total":1}}`, "duplicate"},
		"list of counts":      {`{"results":[` + goodResult + `],"counts":[]}`, "type"},
		"number of counts":    {`{"results":[` + goodResult + `],"counts":1}`, "type"},
		"unknown in start":    {edit(`"Line":1`, `"extra":1,"Line":1`), "unknown field"},
		"null result":         {document("null"), `missing "status"`},
		"new status":          {edit("PASS", "SKIP"), "status must be"},
		"lower-case status":   {edit("PASS", "pass"), "status must be"},
		"empty status":        {edit("PASS", ""), "status must be"},
		"padded status":       {edit("PASS", "PASS "), "status must be"},
		"number status":       {edit(`"PASS"`, "0"), "type"},
		"null status":         {edit(`"PASS"`, "null"), `missing "status"`},
		"no status":           {edit(`"status":"PASS",`, ""), `missing "status"`},
		"capital Status":      {edit(`"status"`, `"Status"`), "unknown field"},
		"duplicate status":    {edit(`"status":"PASS"`, `"status":"FAIL","status":"PASS"`), "duplicate"},
		"no code":             {edit(`"code":"c",`, ""), `missing "code"`},
		"no subject":          {edit(`"subject":"s",`, ""), `missing "subject"`},
		"no message":          {edit(`"message":"m",`, ""), `missing "message"`},
		"no filename":         {edit(`"Filename":"a.tf",`, ""), "Filename"},
		"no line":             {edit(`"Line":1,`, ""), "Start/Line"},
		"no end":              {edit(`,"End":{"Line":1,"Column":4,"Byte":5}`, ""), "range/End"},
		"null range":          {document(`{"status":"PASS","code":"c","subject":"s","message":"m","range":null}`), "type"},
		"empty range":         {document(`{"status":"PASS","code":"c","subject":"s","message":"m","range":{}}`), "Filename"},
		"unknown in range":    {edit(`"Filename"`, `"extra":1,"Filename"`), "unknown field"},
		"bad status no range": {document(`{"status":"SKIP","code":"c","subject":"s","message":"m"}`), "status must be"},
		"control no range":    {document(`{"status":"PASS","code":"c","subject":"s\n","message":"m"}`), "control"},
		"negative line":       {edit(`"Line":1`, `"Line":-1`), "negative"},
		"fractional line":     {edit(`"Line":1`, `"Line":1.5`), "type"},
		"forged line":         {edit(`"m"`, `"m\nPASS x y: z"`), "control"},
		"terminal escape":     {edit(`"a.tf"`, `"\u001b[2J"`), "control"},
		"C1 control":          {edit(`"s"`, `"s\u009b"`), "control"},
		"bad after good":      {document(goodResult, strings.Replace(goodResult, "PASS", "MAYBE", 1)), "/results/1"},
		"unknown inner field": {edit(`"code"`, `"extra":"hunter2","code"`), "unknown field"},
	} {
		t.Run(name, func(t *testing.T) {
			rs, err := report.Read(strings.NewReader(tc.doc))
			if err == nil || rs != nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "hunter2") {
				t.Fatalf("got %v, %v; want error containing %q", rs, err, tc.want)
			}
		})
	}
	if _, err := report.Read(iotest.ErrReader(errors.New("gone"))); err == nil {
		t.Fatal("a failed read is not a report")
	}
}
