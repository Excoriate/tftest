package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/Excoriate/tftest/internal/terminal"
	"github.com/spf13/pflag"
)

// usageError says what was wrong and what to type next.
type usageError struct{ msg, hint string }

func (e usageError) Error() string { return e.msg }

func seeHelp(command string) string { return "Run tftest help " + command }

const seeAll = "Run tftest --help to see every command"

// complain writes an error for a person. It can repeat a mistyped argument.
func complain(stderr io.Writer, err error) {
	fmt.Fprintln(stderr, "tftest:", terminal.Clean(err.Error()))
	var usage usageError
	if errors.As(err, &usage) && usage.hint != "" {
		fmt.Fprintf(stderr, "  %s\n", terminal.Clean(usage.hint))
	}
}

// closest returns the candidate a typo most likely meant, or "" when none is
// near. Ties go to the first candidate so the answer is stable.
func closest(typed string, candidates []string) string {
	typed = strings.ToLower(typed)
	length := len([]rune(typed))
	if length < 2 || length > 40 {
		return ""
	}
	best, limit := "", max(1, min(length/3, 2))
	for _, c := range candidates {
		if d := distance(typed, c); d <= limit {
			best, limit = c, d-1
		}
	}
	return best
}

// distance counts insertions, deletions, substitutions and swapped neighbors.
func distance(a, b string) int {
	x, y := []rune(a), []rune(b)
	d := make([][]int, len(x)+1)
	for i := range d {
		d[i] = make([]int, len(y)+1)
		d[i][0] = i
	}
	for j := range d[0] {
		d[0][j] = j
	}
	for i := 1; i <= len(x); i++ {
		for j := 1; j <= len(y); j++ {
			cost := 1
			if x[i-1] == y[j-1] {
				cost = 0
			}
			d[i][j] = min(d[i-1][j]+1, d[i][j-1]+1, d[i-1][j-1]+cost)
			if i > 1 && j > 1 && x[i-1] == y[j-2] && x[i-2] == y[j-1] {
				d[i][j] = min(d[i][j], d[i-2][j-2]+1)
			}
		}
	}
	return d[len(x)][len(y)]
}

func didYouMean(command string) string { return fmt.Sprintf("Did you mean tftest %s?", command) }

// unknownCommand only names a guess. Nothing runs it.
func unknownCommand(args, subs []string) error {
	if len(subs) > 0 {
		e := usageError{msg: fmt.Sprintf("unknown command %q", args[0]+" "+args[1]), hint: seeHelp(args[0])}
		if near := closest(args[1], subs); near != "" {
			e.hint = didYouMean(args[0] + " " + near)
		}
		return e
	}
	e := usageError{msg: fmt.Sprintf("unknown command %q", args[0]), hint: seeAll}
	// Someone may type only the second word, as in tftest inputs.
	full := map[string]string{helpFlag: helpFlag, versionFlag: versionFlag}
	words := []string{}
	for _, c := range commands {
		first, second, two := strings.Cut(c.name, " ")
		if _, seen := full[first]; !seen {
			words, full[first] = append(words, first), first
		}
		if two {
			words, full[second] = append(words, second), c.name
		}
	}
	words = append(words, helpFlag, versionFlag)
	if near := closest(args[0], words); near != "" {
		e.hint = didYouMean(full[near])
	} else if strings.HasPrefix(args[0], "-") {
		e.hint = "Put the command first, as in tftest lint --format json"
	} else if _, err := os.Stat(args[0]); err == nil {
		e.hint = "Put a command before the path, as in tftest lint PATH"
	}
	return e
}

func flagNames(c command) []string {
	names := make([]string, 0, len(c.flags)+1)
	for _, f := range c.flags {
		names = append(names, f.name)
	}
	return append(names, "help")
}

// flagError explains a pflag error in terms of the command table.
func flagError(c command, err error) error {
	e := usageError{msg: err.Error(), hint: seeHelp(c.name)}
	var unknown *pflag.NotExistError
	var noValue *pflag.ValueRequiredError
	var badValue *pflag.InvalidValueError
	switch {
	case errors.As(err, &unknown):
		typed := unknown.GetSpecifiedName()
		if s := unknown.GetSpecifiedShortnames(); s != "" {
			typed, _, _ = strings.Cut(s, "=") // -format json
		}
		if near := closest(typed, flagNames(c)); near != "" {
			e.hint = fmt.Sprintf("Did you mean --%s? %s", near, seeHelp(c.name))
			break
		}
		owners := namesWhere(func(o command) bool { _, ok := o.flag(typed); return ok })
		if len(owners) > 0 && len(owners) <= 6 {
			e.hint = fmt.Sprintf("--%s works with %s. %s", typed, list(owners, "and"), seeHelp(c.name))
		}
	case errors.As(err, &noValue):
		e.msg = fmt.Sprintf("--%s needs a value", noValue.GetSpecifiedName())
		e.hint = flagRow(c, noValue.GetSpecifiedName())
	case errors.As(err, &badValue):
		e.msg = fmt.Sprintf("--%s does not accept %q", badValue.GetFlag().Name, badValue.GetValue())
		e.hint = flagRow(c, badValue.GetFlag().Name)
	}
	return e
}

func flagRow(c command, name string) string {
	f, _ := c.flag(name)
	return f.label() + "  " + f.usage
}

func choiceError(c command, f flagSpec, typed string) error {
	e := usageError{
		msg:  fmt.Sprintf("--%s does not accept %q; use %s", f.name, typed, list(f.choices, "or")),
		hint: seeHelp(c.name),
	}
	if near := closest(typed, f.choices); near != "" {
		e.hint = fmt.Sprintf("Did you mean --%s %s?", f.name, near)
	}
	return e
}

func validChoice(f flagSpec, value string) bool {
	return len(f.choices) == 0 || slices.Contains(f.choices, value)
}
