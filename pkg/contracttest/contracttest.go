// Package contracttest checks Terraform input validations from a Go test,
// without running Terraform.
//
//	func TestName(t *testing.T) {
//		module := contracttest.Load(t, "./module")
//		contracttest.Run(t, module,
//			contracttest.Accept("name", "dev"),
//			contracttest.Reject("name", "ab", contracttest.Message("Use at least three characters.")),
//		)
//	}
//
// Values are plain Go and convert as encoding/json would encode them: nil, a nil
// pointer, a nil slice and a nil map are null, and struct fields take their
// attribute name from a json tag. A value that encoding/json would alter, such
// as a struct with an untagged field, fails its case instead.
//
// That includes a zero or empty field that omitempty or omitzero leaves out: the
// case would test the module's default. Use a pointer for an optional attribute,
// so that nil leaves it out and a pointer to zero tests zero:
//
//	type Disk struct {
//		Size *int `json:"size,omitempty"`
//	}
package contracttest

import (
	"flag"
	"fmt"
	"maps"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Excoriate/tftest/pkg/contract"
	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2"
	"github.com/zclconf/go-cty/cty"
)

// Case is one expectation about a variable. Build it with Accept or Reject on
// the line a failure should name.
type Case struct {
	contract     contract.Case
	at           position
	badValue     string
	badGiven     map[string]string // by variable; the last Given decides
	badMessage   bool
	allowUnknown bool
}

// Option adjusts one case.
type Option func(*Case)

// Load reads the module in dir, relative to the test's directory, and stops the
// test if any part of it could not be read.
func Load(tb testing.TB, dir string) *contract.Module {
	tb.Helper()
	m, results := contract.Load(dir)
	if len(results) > 0 {
		lines := make([]string, 0, len(results))
		for _, r := range results {
			lines = append(lines, describe(r, r.Range))
		}
		tb.Fatalf("cannot test this module:\n%s", strings.Join(lines, "\n"))
	}
	if len(m.Variables) == 0 {
		tb.Fatalf("%s declares no Terraform variables", dir)
	}
	return m
}

// Accept expects every validation of the variable to pass. See the package
// documentation for how value converts.
func Accept(variable string, value any, opts ...Option) Case {
	return newCase(contract.Case{Variable: variable, Accept: true}, value, opts)
}

// Reject expects at least one validation of the variable to fail. See the package
// documentation for how value converts.
func Reject(variable string, value any, opts ...Option) Case {
	return newCase(contract.Case{Variable: variable}, value, opts)
}

func newCase(base contract.Case, value any, opts []Option) Case {
	c := Case{contract: base, at: callerPosition(2)}
	var err error
	if c.contract.Value, err = toValue(value); err != nil {
		c.badValue = err.Error()
	}
	for _, opt := range opts {
		opt(&c)
	}
	return c
}

// Given sets another variable for this case. Variables not given use their
// defaults. The last Given for a name wins.
func Given(name string, value any) Option {
	converted, err := toValue(value)
	return func(c *Case) {
		if c.contract.Given == nil {
			c.contract.Given, c.badGiven = map[string]cty.Value{}, map[string]string{}
		}
		delete(c.contract.Given, name)
		delete(c.badGiven, name)
		if err != nil {
			c.badGiven[name] = err.Error()
			return
		}
		c.contract.Given[name] = converted
	}
}

// Message requires a rejecting validation to have exactly this error message.
// The last Message wins.
func Message(text string) Option {
	return func(c *Case) {
		c.badMessage = c.contract.Accept || text == ""
		c.contract.Message = text
	}
}

// AllowUnknown skips the case, instead of failing it, when TFTest cannot decide
// the answer offline. Go prints skipped tests only with -v.
func AllowUnknown() Option {
	return func(c *Case) { c.allowUnknown = true }
}

// Run checks each case in a subtest named variable/accept/N or
// variable/reject/N, where N counts from one for each variable and expectation.
// A failure names the line that built the case and never shows its value.
func Run(t *testing.T, m *contract.Module, cases ...Case) {
	t.Helper()
	if m == nil || len(cases) == 0 {
		t.Fatal("Run needs a module and at least one case")
	}
	counts := map[string]int{}
	for _, c := range cases {
		name := c.contract.Variable + "/reject"
		if c.contract.Accept {
			name = c.contract.Variable + "/accept"
		}
		counts[name]++
		t.Run(fmt.Sprintf("%s/%d", name, counts[name]), func(t *testing.T) { c.check(t, m) })
	}
}

// invalid says why the case cannot be checked, or returns "".
func (c Case) invalid() string {
	switch {
	case c.badValue != "":
		return c.badValue
	case len(c.badGiven) > 0:
		name := slices.Min(slices.Collect(maps.Keys(c.badGiven)))
		return "given " + name + ": " + c.badGiven[name]
	case c.badMessage:
		return "Message needs a rejected case and some text"
	}
	return ""
}

func (c Case) check(t *testing.T, m *contract.Module) {
	if why := c.invalid(); why != "" {
		c.at.log(t, c.contract.Variable+": "+why)
		t.FailNow()
	}
	result, where := evaluate(m, c.contract)
	if result.Status == diagnostic.Pass {
		return
	}
	c.at.log(t, describe(result, where))
	if result.Status == diagnostic.Unknown && c.allowUnknown {
		t.SkipNow()
	}
	t.FailNow()
}

// evaluate also returns the source to show: the first rejecting validation, or
// the location of the result when nothing rejected the value.
func evaluate(m *contract.Module, c contract.Case) (diagnostic.Result, hcl.Range) {
	result, truths := contract.Evaluate(m, c)
	if i := slices.Index(truths, false); i >= 0 {
		return result, m.Variables[c.Variable].Rules[i].Range
	}
	return result, result.Range
}

func describe(r diagnostic.Result, at hcl.Range) string {
	return r.Subject + ": " + r.Message + source(at)
}

func source(at hcl.Range) string {
	switch {
	case at.Filename == "":
		return ""
	case at.Start.Line == 0:
		return " (" + at.Filename + ")"
	default:
		return fmt.Sprintf(" (%s:%d)", at.Filename, at.Start.Line)
	}
}

type position struct {
	file string
	line int
}

func callerPosition(skip int) position {
	_, file, line, _ := runtime.Caller(skip + 1)
	return position{file, line}
}

// log writes the line t.Log would write if it were called at p. t.Helper cannot
// do this: a case is built before the subtest that checks it starts.
func (p position) log(t *testing.T, message string) {
	file := filepath.Base(p.file)
	if f := flag.Lookup("test.fullpath"); f != nil && f.Value.String() == "true" {
		file = p.file
	}
	_, _ = fmt.Fprintf(t.Output(), "%s:%d: %s\n", file, p.line, message)
}
