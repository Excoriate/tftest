package ui

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/Excoriate/tftest/internal/terminal"
	"github.com/Excoriate/tftest/pkg/diagnostic"
)

// Commands a hint may name. All of them are offline: none runs Terraform or Go.
const (
	inspect    = "inspect"
	lint       = "lint"
	boundaries = "boundaries"
	coverage   = "coverage"
	inputs     = "test inputs"
	generate   = "generate"
	suggest    = "suggest"
	starter    = "init"
	computed   = "computed"
	release    = "release"
	property   = "property"
	help       = "help"
)

// Commands that only the problem side of a hint names.
const (
	mutate  = "mutate"
	compare = "compare"
	plan    = "test plan"
	verify  = "verify"
)

// Result codes that more than one hint depends on.
const (
	mismatch   = "mismatch"
	mutation   = "mutation"
	message    = "message"
	suite      = "suite"
	givenValue = "given"
)

// Codes made here, because one result code can need different advice.
const (
	sizeMismatch = "mismatch size" // a rule of the variable compares sizes
	sizeChange   = "unchecked size"
	missingSuite = "suite missing"
	badDefault   = "default rejected"
	missingGiven = "given missing"
	olderEngine  = "engine older"
)

const (
	fixDeclaration = "Fix the declaration, then check that it loads:"
	seeDeclared    = "See the declared names, types and validation counts:"
	decide         = "Decide whether the rule or the case is wrong, change that one, then run this again."
	decideSize     = "Decide whether the rule or the case is wrong. See where the limits are:"
	baseline       = "The suite must pass before this check means anything:"
	seeUndecided   = "See which cases could not be decided:"
	seeSuggestions = "Get a case for each gap, and decide whether it is right:"
	useConstant    = "Write the pattern as a constant in the condition, then:"
	askTerraform   = "Terraform can decide this. Print a native test to review and run yourself:"
	followMessage  = "Do what the message above says, then run this again."
	breaking       = "Undo this change, or publish it as a breaking release and tell your callers."
	seeCalls       = "Print the calls that break, as cases you can keep:"
	readAnswers    = "Read what each answer means:"
	readHelp       = "Read what this command needs and reports:"
)

type kind struct {
	status  diagnostic.Status
	command string // empty matches any command
	code    string
}

// hint without a command is a step no command can take.
type hint struct{ why, command string }

var hints = map[kind]hint{
	{diagnostic.Fail, "", mismatch}:       {decide, ""},
	{diagnostic.Fail, "", sizeMismatch}:   {decideSize, boundaries},
	{diagnostic.Fail, lint, mismatch}:     {"Change the default or the rule that rejects it, then:", lint},
	{diagnostic.Fail, mutate, mismatch}:   {baseline, inputs},
	{diagnostic.Fail, coverage, mismatch}: {baseline, inputs},
	{diagnostic.Fail, compare, mismatch}:  {baseline, inputs},
	{diagnostic.Fail, computed, mismatch}: {baseline, inputs},
	{diagnostic.Fail, plan, mismatch}:     {"Look for the same mismatch without Terraform:", inputs},
	{diagnostic.Fail, "", "coverage"}:     {"Draft cases for every rule, and copy the missing ones after review:", starter},
	{diagnostic.Fail, "", mutation}:       {seeSuggestions, suggest},
	{diagnostic.Fail, "", "changed"}:      {"Existing callers may break. Search for more calls that do:", release},
	{diagnostic.Fail, "", "removed"}:      {breaking, ""},

	{diagnostic.Fail, release, "break-rule"}:            {seeCalls, release},
	{diagnostic.Fail, release, "break-type"}:            {seeCalls, release},
	{diagnostic.Fail, release, "break-removed"}:         {breaking, ""},
	{diagnostic.Fail, release, "break-output"}:          {breaking, ""},
	{diagnostic.Fail, release, "break-required"}:        {"Give the new input a default, or publish this as a breaking release.", ""},
	{diagnostic.Fail, release, "break-default-removed"}: {"Keep the default, or publish this as a breaking release.", ""},
	{diagnostic.Fail, release, "break-default"}:         {"Change the default or the rule that rejects it, then run this again.", ""},
	{diagnostic.Fail, release, "break-ephemeral"}:       {breaking, ""},
	{diagnostic.Fail, release, "break-message"}:         {"Correct the error message at the place named above, then run this again.", ""},
	{diagnostic.Fail, release, "break-value"}:           {"Correct the expression at the place named above, then run this again.", ""},
	{diagnostic.Fail, release, "break-module"}:          {"Correct the new version at the place named above, then run this again.", ""},
	{diagnostic.Unknown, release, "unchecked"}:          {"Read these changes yourself: TFTest can neither show a break nor rule one out.", ""},
	{diagnostic.Unknown, release, sizeChange}:           {"Read these changes yourself. See where the new limits are:", boundaries},

	{diagnostic.Error, "", "pattern"}:      {"Fix the pattern, then:", lint},
	{diagnostic.Error, "", "variable"}:     {seeDeclared, inspect},
	{diagnostic.Error, "", givenValue}:     {"Correct the value under given in the suite, then run this again.", ""},
	{diagnostic.Error, "", badDefault}:     {"Change that default or the rule that rejects it, then run this again.", ""},
	{diagnostic.Error, "", suite}:          {"Correct the suite at the place named above, then run this again.", ""},
	{diagnostic.Error, "", missingSuite}:   {"Draft a suite from what the module does today, review it, and save it as tftest.yaml:", starter},
	{diagnostic.Error, "", "load"}:         {"Check the path, and that you may read it, then run this again.", ""},
	{diagnostic.Error, "", "interrupted"}:  {"Run this again to check everything.", ""},
	{diagnostic.Error, "", "native_error"}: {"Look for the failing case without Terraform:", inputs},
	{diagnostic.Error, "", missingGiven}:   {"Add the variables named above under given in the suite, then run this again.", ""},
	{diagnostic.Error, "", "init"}:         {followMessage, ""},
	{diagnostic.Error, "", "isolation"}:    {followMessage, ""},
	{diagnostic.Error, "", "generate"}:     {followMessage, ""},
	{diagnostic.Error, verify, "disagree"}: {"TFTest and the engine judge this rule differently. Rely on the engine, and read what this means:", help},
	{diagnostic.Error, "", "syntax"}:       {fixDeclaration, inspect},
	{diagnostic.Error, "", "parse"}:        {"Fix the syntax, then check that it loads:", inspect},
	{diagnostic.Error, "", "declaration"}:  {fixDeclaration, inspect},
	{diagnostic.Error, "", "duplicate"}:    {fixDeclaration, inspect},
	{diagnostic.Error, "", "attribute"}:    {fixDeclaration, inspect},
	{diagnostic.Error, "", "type"}:         {fixDeclaration, inspect},
	{diagnostic.Error, "", "nullable"}:     {fixDeclaration, inspect},
	{diagnostic.Error, "", "default"}:      {fixDeclaration, inspect},
	{diagnostic.Error, "", "block"}:        {fixDeclaration, inspect},
	{diagnostic.Error, "", "validation"}:   {fixDeclaration, inspect},
	{diagnostic.Error, "", message}:        {"Correct the error message at the place named above, then run this again.", ""},
	{diagnostic.Error, "", "module"}:       {"Correct the module at the place named above, then run this again.", ""},
	{diagnostic.Error, "", "reference"}:    {fixDeclaration, inspect},

	{diagnostic.Unknown, "", "pattern"}:                {useConstant, lint},
	{diagnostic.Unknown, "", "expression"}:             {askTerraform, generate},
	{diagnostic.Unknown, "", message}:                  {askTerraform, generate},
	{diagnostic.Unknown, "", givenValue}:               {askTerraform, generate},
	{diagnostic.Unknown, "", "module"}:                 {askTerraform, generate},
	{diagnostic.Unknown, "", "number"}:                 {"Use a number inside the range named above, then run this again.", ""},
	{diagnostic.Unknown, "", "unsupported_file"}:       {"TFTest reads native .tf files only. Check this module with Terraform or OpenTofu.", ""},
	{diagnostic.Unknown, "", "no_rules"}:               {seeDeclared, inspect},
	{diagnostic.Unknown, "", "input"}:                  {"Compare the case with the declared type:", inspect},
	{diagnostic.Unknown, "", "empty"}:                  {seeDeclared, inspect},
	{diagnostic.Unknown, "", suite}:                    {seeDeclared, inspect},
	{diagnostic.Unknown, "", "coverage"}:               {seeUndecided, inputs},
	{diagnostic.Unknown, "", mutation}:                 {"Check that every rule has its own cases:", coverage},
	{diagnostic.Unknown, "", "boundary"}:               {"Test this limit with your own accept and reject cases:", inputs},
	{diagnostic.Unknown, "", "native_skip"}:            {"Look for the earlier failure without Terraform:", inputs},
	{diagnostic.Unknown, "", "no_modules"}:             {"Check the directory, then run this again.", ""},
	{diagnostic.Unknown, computed, "no_case"}:          {"Draft accepted cases from what the module does today, and review them:", starter},
	{diagnostic.Unknown, computed, "undecided"}:        {readAnswers, help},
	{diagnostic.Unknown, computed, "engine-dependent"}: {readAnswers, help},
	{diagnostic.Unknown, verify, "engine"}:             {"Plan the module yourself to see the engine's own error.", ""},
	{diagnostic.Unknown, verify, olderEngine}:          {"See which rules older engines refuse:", inputs},
	{diagnostic.Unknown, verify, missingGiven}:         {"Add the variables named above under given in the suite, then run this again.", ""},
}

// reasons say what stopped the evaluator when the result message does not.
var reasons = map[string]string{
	"expression": "The condition uses a function, reference or value that TFTest cannot evaluate offline.",
	message:      "The error message uses something TFTest cannot evaluate offline.",
	"no_rules":   "The variable has no validation block, so no value can be rejected.",
	"input":      "The case could not be converted to the declared type.",
}

// kindOf refines the code where the same one needs different advice.
func (p *page) kindOf(c check) kind {
	k := kind{c.status, p.command, c.code}
	sizes := covers(p.source(c.at.Filename).limits, c.at.Start.Line)
	native := c.code == "native_error" || c.code == "engine"
	switch {
	case c.code == givenValue && strings.HasPrefix(c.message, "Default of "):
		k.code = badDefault
	case c.code == suite && strings.HasPrefix(c.message, "cannot read suite ") && !strings.Contains(c.message, ": it is "):
		// Something else in its place, such as a pipe, has to go first.
		k.code = missingSuite
	case native && strings.Contains(c.message, "Add under given:"):
		k.code = missingGiven
	case native && strings.Contains(c.message, "--older-engines"):
		k.code = olderEngine
	case c.code == "unchecked" && sizes:
		k.code = sizeChange
	case c.code == mismatch && sizes:
		k.code = sizeMismatch
	}
	return k
}

// hintFor prefers advice for this command, then for the refined code.
func (p *page) hintFor(c check) (hint, bool) {
	refined := p.kindOf(c).code
	for _, k := range []kind{{c.status, p.command, refined}, {c.status, p.command, c.code}, {c.status, "", refined}, {c.status, "", c.code}} {
		if h, ok := hints[k]; ok {
			return h, true
		}
	}
	return hint{}, false
}

// next returns the one suggested step for a problem.
func (p *page) next(c check) (why, line string) {
	h, ok := p.hintFor(c)
	switch {
	case !ok:
		return readHelp, strings.TrimSpace("tftest " + help + " " + p.command)
	case h.command == "":
		return h.why, ""
	case h.command == help:
		return h.why, "tftest " + help + " " + p.command
	case h.command == release:
		return h.why, p.releaseLine(c)
	}
	target := placeholder
	switch {
	case p.kindOf(c).code == missingSuite:
		// The directory of a suite is also its module, unless the suite says otherwise.
		if len(p.target) == 1 {
			target = typed(h.command, p.target)
		}
	case readsModule[h.command]:
		target = moduleDir(c)
	case len(p.target) == 1 && isTree(p.target[0]) && !takesTree[h.command]:
		target = moduleDir(c) // the one module of the tree that has the problem
	}
	if target == placeholder && readsModule[h.command] == readsModule[p.command] {
		target = typed(h.command, p.target)
	}
	line = "tftest " + h.command + " " + target
	if p.kindOf(c).code == olderEngine {
		line += " --older-engines"
	}
	return h.why, line
}

// releaseLine compares the versions of the command that ran. The result points
// into the new one.
func (p *page) releaseLine(c check) string {
	old, next := typed(release, p.target), moduleDir(c)
	if old == placeholder {
		old = "OLD_DIR"
	}
	if next == placeholder {
		next = "NEW_DIR"
	}
	line := "tftest release " + old + " --against " + next
	if p.command == release {
		line += " --cases"
	}
	return line
}

var plainPath = regexp.MustCompile(`^[A-Za-z0-9_./][A-Za-z0-9_./@%+=,-]*$`)

const placeholder = "PATH"

// readsModule lists the commands whose PATH is a module. For the others it is a
// directory with a suite, so one kind of path does not fit the other.
var readsModule = map[string]bool{inspect: true, lint: true, boundaries: true, property: true, starter: true}

var takesTree = map[string]bool{lint: true, inputs: true, coverage: true}

func isTree(path string) bool { return filepath.Base(path) == "..." }

// typed repeats the arguments a person gave when command accepts them and a
// shell would read them back unchanged. Single quotes mean the same in every
// shell as long as the text has no quote or backslash.
func typed(command string, given []string) string {
	if len(given) == 0 {
		return placeholder
	}
	words := slices.Clone(given)
	last := words[len(words)-1]
	if strings.HasPrefix(last, "-") || last == "" || (!takesTree[command] && isTree(last)) {
		return placeholder
	}
	if !plainPath.MatchString(last) {
		if terminal.Clean(last) != last || strings.ContainsAny(last, `'\`) {
			return placeholder
		}
		words[len(words)-1] = "'" + last + "'"
	}
	return strings.Join(words, " ")
}

// moduleDir comes from a report, which another tool may have written, so it is
// only used when it needs no quoting at all.
func moduleDir(c check) string {
	if c.at.Filename == "" || c.at.Start.Line < 1 {
		return placeholder
	}
	dir := filepath.ToSlash(filepath.Dir(c.at.Filename))
	if strings.HasPrefix(c.at.Filename, "<") || !plainPath.MatchString(dir) {
		return placeholder
	}
	return dir
}
