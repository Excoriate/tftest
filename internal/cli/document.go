package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Excoriate/tftest/internal/disk"
	"github.com/Excoriate/tftest/internal/terminal"
	"github.com/Excoriate/tftest/pkg/contract"
	"github.com/Excoriate/tftest/pkg/diagnostic"
	"go.yaml.in/yaml/v3"
)

// document is what a command prints for another program or file, as opposed to
// a report. Only text goes to stdout.
type document struct {
	text  string
	notes []string // for the person, on stderr
	code  int      // 0 complete, 1 error, 2 something is missing
}

func (d document) write(out, stderr io.Writer) (int, error) {
	if _, err := io.WriteString(out, d.text); err != nil {
		return 1, err
	}
	for i, note := range d.notes {
		prefix := "tftest: "
		if i > 0 {
			prefix = "  "
		}
		fmt.Fprintln(stderr, prefix+terminal.Clean(note))
	}
	return d.code, nil
}

// blocked explains why nothing was printed. A result never holds a case value.
func blocked(why string, results []diagnostic.Result) document {
	d := document{notes: []string{why}, code: diagnostic.ExitCode(results)}
	for _, r := range results {
		if r.Status == diagnostic.Pass {
			continue
		}
		line := fmt.Sprintf("%s %s: %s", r.Status, r.Subject, r.Message)
		if r.Range.Filename != "" {
			line += fmt.Sprintf(" (%s:%d)", r.Range.Filename, r.Range.Start.Line)
		}
		d.notes = append(d.notes, line)
	}
	return d
}

// remark is a case with the comment to print above it.
type remark struct {
	c     contract.Case
	lines []string
}

const commentWidth = 76

func comment(indent, text string) string {
	var b strings.Builder
	line := indent + "#"
	for _, word := range strings.Fields(terminal.Clean(text)) {
		if len(line)+1+len(word) > commentWidth && line != indent+"#" {
			b.WriteString(line + "\n")
			line = indent + "#"
		}
		line += " " + word
	}
	b.WriteString(line + "\n")
	return b.String()
}

// commented writes each case as an entry of its own, because the short form has
// no place for a comment. The result is parsed again before anyone sees it.
func commented(header []string, module string, remarks []remark) (string, error) {
	var b strings.Builder
	for _, line := range header {
		b.WriteString(comment("", line))
	}
	want := contract.Suite{Module: module}
	if module != "" {
		field, err := encode(yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{plain("module"), quoted(module)}})
		if err != nil {
			return "", err
		}
		b.WriteString(field)
	}
	b.WriteString("cases:\n")
	for _, r := range remarks {
		want.Cases = append(want.Cases, r.c)
		entry, err := entryOf(r.c)
		if err != nil {
			return "", err
		}
		for _, line := range r.lines {
			b.WriteString(comment("  ", line))
		}
		b.WriteString(entry)
	}
	text := b.String()
	got, err := contract.ParseSuite([]byte(text))
	if err != nil {
		return "", errUnwritable
	}
	a, errA := contract.FormatSuite(got)
	z, errZ := contract.FormatSuite(want)
	if errA != nil || errZ != nil || !bytes.Equal(a, z) {
		return "", errUnwritable
	}
	return text, nil
}

var errUnwritable = errors.New("a case cannot be written as YAML")

func plain(s string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Value: s} }

func quoted(s string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s, Style: yaml.DoubleQuotedStyle}
}

func encode(n yaml.Node) (string, error) {
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := errors.Join(enc.Encode(&n), enc.Close()); err != nil {
		return "", errUnwritable
	}
	return b.String(), nil
}

// entryOf rewrites the short form FormatSuite gives one case as a list entry, so
// that package keeps deciding how a value is spelled.
func entryOf(c contract.Case) (string, error) {
	data, err := contract.FormatSuite(contract.Suite{Cases: []contract.Case{c}})
	if err != nil {
		return "", err
	}
	var doc struct {
		Given     yaml.Node `yaml:"given"`
		Variables map[string]struct {
			Accept  []yaml.Node `yaml:"accept"`
			Reject  []yaml.Node `yaml:"reject"`
			Message yaml.Node   `yaml:"message"`
		} `yaml:"variables"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return "", errUnwritable
	}
	fields, ok := doc.Variables[c.Variable]
	values, expect := fields.Reject, "reject"
	if c.Accept {
		values, expect = fields.Accept, "accept"
	}
	if !ok || len(values) != 1 {
		return "", errUnwritable
	}
	entry := &yaml.Node{Kind: yaml.MappingNode}
	put := func(key string, value *yaml.Node) { entry.Content = append(entry.Content, plain(key), value) }
	put("variable", quoted(c.Variable))
	entry.Content[1].Style = 0
	put("value", &values[0])
	if doc.Given.Kind != 0 {
		put("given", &doc.Given)
	}
	put("expect", plain(expect))
	if fields.Message.Kind != 0 {
		put("message", &fields.Message)
	}
	text, err := encode(yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{
		plain("cases"), {Kind: yaml.SequenceNode, Content: []*yaml.Node{entry}},
	}})
	return strings.TrimPrefix(text, "cases:\n"), err
}

// moduleField is the module line for a suite saved beside the one that was read.
func (q request) moduleField(s contract.Suite) string {
	base := q.path
	switch {
	case q.suite == "-":
		base = "."
	case q.suite != "":
		base = filepath.Dir(disk.Follow(q.suite))
	}
	rel, err := filepath.Rel(resolve(base), resolve(s.Module))
	switch {
	case err != nil:
		return s.Module
	case rel == ".":
		return ""
	}
	return filepath.ToSlash(rel)
}

func count(n int, noun string) string {
	if n != 1 {
		noun += "s"
	}
	return fmt.Sprintf("%d %s", n, noun)
}

var plainPath = regexp.MustCompile(`^[A-Za-z0-9_./][A-Za-z0-9_./@%+=,-]*$`)

// pathWord repeats a path only when a shell reads it back unchanged.
func pathWord(path string) string {
	if !plainPath.MatchString(path) {
		return "PATH"
	}
	return path
}
