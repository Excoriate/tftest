package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/Excoriate/tftest/internal/caseinfo"
	"github.com/Excoriate/tftest/pkg/contract"
	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2"
)

// timings gives each answer a status and fixed words. Needing a known value is a
// property of the module, not a defect, so it passes under its own code.
var timings = map[contract.Timing]struct {
	status  diagnostic.Status
	message string
}{
	contract.TimingPlan:            {diagnostic.Pass, "plan settles this even when the value is computed"},
	contract.TimingCanWait:         {diagnostic.Pass, "can wait until apply when the value is computed"},
	contract.TimingMustBeKnown:     {diagnostic.Pass, "must be known at plan; plan fails when it is computed"},
	contract.TimingEngineDependent: {diagnostic.Pass, "depends on the version: before Terraform 1.12 and OpenTofu 1.10, plan leaves this rule open or fails"},
	contract.TimingUndecided:       {diagnostic.Unknown, "could not be decided offline"},
}

func computed(m *contract.Module, s contract.Suite, q request) []diagnostic.Result {
	// An accepted case the module rejects says nothing about computed values.
	var wrong, out []diagnostic.Result
	for _, r := range contract.TestInputs(m, s) {
		if r.Status == diagnostic.Fail || r.Status == diagnostic.Error {
			wrong = append(wrong, r)
		}
		// The answers below assume the cases themselves hold on older engines.
		if q.olderEngines && r.Status == diagnostic.Unknown {
			out = append(out, r)
		}
	}
	if len(wrong) > 0 {
		return wrong
	}
	for _, t := range contract.ComputedInputs(m, s) {
		say, known := timings[t.Timing]
		if !known {
			say = timings[contract.TimingUndecided]
		}
		subject := t.Input + " " + t.Meta
		if t.Rule > 0 {
			subject = fmt.Sprintf("%s rule %d", t.Input, t.Rule)
			// A rule of another variable can read this input.
			if owner := ruleOwner(m, t); owner != "" && owner != inputName(t.Input) {
				subject += " of var." + owner
			}
		}
		if t.Timing == contract.TimingEngineDependent {
			const before = "depends on the version: before Terraform 1.12 and OpenTofu 1.10, plan "
			switch { // an open rule waits, an open count does not
			case !t.OlderFails:
				say.message = "depends on the version: Terraform 1.12 and OpenTofu 1.10 changed what && and || make of an unknown or failed operand"
			case t.Meta != "" && t.CallerDecides:
				say.message = before + "can fail to settle this " + t.Meta
			case t.Meta != "":
				say.message = before + "cannot settle this " + t.Meta + " and fails"
			case t.CallerDecides:
				say.message = before + "can leave this rule open or fail"
			}
			if q.olderEngines {
				say.status = diagnostic.Unknown
			}
		}
		message := say.message
		if t.CallerDecides {
			message += "; the caller's value decides"
			if say.status == diagnostic.Unknown {
				message = callerDecides // the answer is open, not missing
			}
		}
		out = append(out, diagnostic.New(say.status, string(t.Timing), subject, message, t.Where))
	}
	for _, name := range slices.Sorted(maps.Keys(m.Variables)) {
		if slices.ContainsFunc(s.Cases, func(c contract.Case) bool { return c.Accept && c.Variable == name }) {
			continue
		}
		// The engine answers for a case it cannot use only when something reads it.
		probe := contract.Suite{Cases: []contract.Case{{Variable: name, Accept: true}}}
		if len(contract.ComputedInputs(m, probe)) > 0 {
			out = append(out, diagnostic.New(diagnostic.Unknown, "no_case", "var."+name, "No accepted case, so nothing is known about this input", m.Variables[name].Range))
		}
	}
	return out
}

const (
	computedCaveat = "These answers hold for the accepted cases in this suite."
	callerDecides  = "the caller's value decides, by what plan already knows of it: type, not null, a prefix, or a range for a number or length"
)

// inputName returns the variable of a part such as var.service.port or var.labels[*].
func inputName(part string) string {
	name := strings.TrimPrefix(part, "var.")
	if i := strings.IndexAny(name, ".["); i >= 0 {
		name = name[:i]
	}
	return name
}

func ruleOwner(m *contract.Module, t contract.InputTiming) string {
	for _, name := range slices.Sorted(maps.Keys(m.Variables)) {
		if rules := m.Variables[name].Rules; t.Rule <= len(rules) && rules[t.Rule-1].Range == t.Where {
			return name
		}
	}
	return ""
}

const releaseCaveat = "Not checked: resources and output values. Finding no break does not prove there is none."

// breaks words each kind of difference without its witness, which holds values.
var breaks = map[string]string{
	"removed":         "Input no longer declared; calls that set it fail",
	"output":          "Output no longer declared; callers that read it fail",
	"required":        "New input without a default; existing calls fail",
	"default-removed": "The default is gone; calls that leave it out fail",
	"default":         "A rule rejects the default; calls that leave it out fail",
	"type":            "A value the old version accepts no longer fits the declaration",
	"rule":            "This rule rejects a call the old version accepts",
	"message":         "The error message of this rule fails, and the plan with it",
	"ephemeral":       "Input no longer ephemeral; calls that pass an ephemeral value fail",
	"value":           "This expression fails, so existing calls get an error instead of a plan",
	"module":          "No call works: the engine refuses the new version as a whole",
}

func breakSubject(b contract.Break) string {
	if b.Kind == "output" {
		return "output " + b.Variable
	}
	return releaseSubject(b.Variable, b.Rule)
}

// wholeModule stands for a difference that no variable or output has alone.
const wholeModule = "module"

// releaseSubject names what a difference is about.
func releaseSubject(name string, rule int) string {
	switch {
	case name == "":
		return wholeModule
	case rule > 0:
		return fmt.Sprintf("%s rule %d", name, rule)
	}
	return name
}

func checkRelease(_ context.Context, q request, in io.Reader) ([]diagnostic.Result, evidence) {
	r, issues, err := q.compareVersions(in)
	read := evidence{source: map[string][]byte{}}
	maps.Copy(read.source, r.old.source)
	maps.Copy(read.source, r.next.source)
	if err != nil {
		return problem("suite", err.Error()), read
	}
	if len(issues) > 0 {
		return issues, read
	}
	var out []diagnostic.Result
	for _, b := range r.Breaks {
		message := breaks[b.Kind]
		if message == "" {
			message = "The versions differ for callers"
		}
		out = append(out, diagnostic.New(diagnostic.Fail, "break-"+b.Kind, breakSubject(b), message, b.Range))
	}
	for _, u := range r.Unchecked {
		out = append(out, diagnostic.New(diagnostic.Unknown, "unchecked", releaseSubject(u.Variable, u.Rule), u.Reason, u.Range))
	}
	for _, b := range r.Loosened {
		out = append(out, diagnostic.New(diagnostic.Pass, "loosened", breakSubject(b), "Accepts a call the old version rejects", b.Range))
	}
	if len(out) == 0 {
		out = append(out, diagnostic.New(diagnostic.Pass, "no_break", "release", "No break found in inputs, rules or output names", hcl.Range{}))
	}
	return out, read
}

type versions struct {
	contract.ReleaseReport
	old, next evidence
}

// compareVersions uses the suite of the old version when there is one. One that
// is there and cannot be read is an error, as in every other command.
func (q request) compareVersions(in io.Reader) (r versions, issues []diagnostic.Result, err error) {
	s, err := q.readSuite(in)
	var none noSuiteError
	if err != nil && (q.suite != "" || !errors.As(err, &none)) {
		return r, nil, err
	}
	dir := q.path
	if !q.pathGiven && q.suite != "" {
		dir = s.Module
	}
	if r.old, issues = q.load(dir); len(issues) > 0 {
		return r, issues, nil
	}
	if r.next, issues = q.load(q.against); len(issues) > 0 {
		return r, issues, nil
	}
	r.ReleaseReport = contract.CheckRelease(r.old.module, r.next.module, s)
	return r, nil, nil
}

// releaseCases writes the calls behind a release report.
func releaseCases(q request, in io.Reader) (document, error) {
	r, issues, err := q.compareVersions(in)
	if err != nil {
		return document{}, usageError{err.Error(), seeHelp(q.command.name)}
	}
	if len(issues) > 0 {
		return blocked("a version cannot be checked", issues), nil
	}
	var remarks []remark
	var missing []string
	add := func(b contract.Break, why string) {
		line := fmt.Sprintf("%s (%s:%d): %s.", breakSubject(b), b.Range.Filename, b.Range.Start.Line, why)
		if b.Witness == nil {
			missing = append(missing, strings.TrimSuffix(line, "."))
			return
		}
		if !caseinfo.Writable(r.old.module, *b.Witness) || !caseinfo.Writable(r.next.module, *b.Witness) {
			missing = append(missing, strings.TrimSuffix(line, ".")+"; "+unwritable)
			return
		}
		remarks = append(remarks, remark{*b.Witness, []string{line}})
	}
	for _, b := range r.Breaks {
		add(b, breaks[b.Kind])
	}
	for _, b := range r.Loosened {
		add(b, "Accepts a call the old version rejects")
	}
	for _, u := range r.Unchecked {
		missing = append(missing, "unchecked "+releaseSubject(u.Variable, u.Rule)+": "+u.Reason)
	}
	d := document{notes: []string{"no call found that the versions treat differently"}}
	if len(remarks) > 0 {
		if d.text, err = commented([]string{
			"Calls that two versions treat differently, written by tftest release.",
			"expect is what the old version does. Save this in the old version's directory.",
		}, "", remarks); err != nil {
			return document{}, err
		}
		d.notes = []string{count(len(remarks), "call") + " treated differently by the two versions"}
	}
	if len(missing) > 0 {
		d.code = 2
		d.notes = append(d.notes, fmt.Sprintf("%d without a call to show:", len(missing)))
		d.notes = append(d.notes, missing...)
	}
	d.notes = append(d.notes, releaseCaveat)
	return d, nil
}
