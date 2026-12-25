package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Excoriate/tftest/internal/disk"
	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2"
)

const (
	suiteFile = "tftest.yaml"
	treeMark  = "..."
)

// treeRoot splits DIR/... into its directory.
func treeRoot(path string) (string, bool) {
	path = filepath.ToSlash(path)
	if path == treeMark {
		return ".", true
	}
	root, ok := strings.CutSuffix(path, "/"+treeMark)
	if ok && root == "" {
		root = "/"
	}
	return root, ok
}

// visit is what one module, or one unreadable directory, produced.
type visit struct {
	dir     string // set in a tree, where each result must name its module
	place   string // the suite or module that was read
	results []diagnostic.Result
	idle    bool // the module was read, and holds nothing this command checks
	read    evidence
}

// tour is every visit of one run.
type tour struct {
	visits []visit
	bare   []string // directories with validations that no suite tests
}

// place is the file or directory that tells two runs of a command apart.
func (q request) place() string {
	switch {
	case q.suite != "":
		return q.suite
	case q.command.readsSuite():
		return disk.Join(q.path, suiteFile)
	}
	return q.path
}

func (q request) checkOne(ctx context.Context, dir string, in io.Reader) visit {
	v := visit{dir: dir, place: q.place()}
	v.results, v.read = q.command.check(ctx, q, in)
	if len(v.results) == 0 {
		v.idle = true
		v.results = []diagnostic.Result{diagnostic.New(diagnostic.Unknown, "empty", q.command.name, "No applicable checks found", hcl.Range{})}
	}
	return v
}

func (q request) tour(ctx context.Context, in io.Reader) tour {
	root, tree := treeRoot(q.path)
	if !tree {
		return tour{visits: []visit{q.checkOne(ctx, "", in)}}
	}
	holds, wanted := holdsModule, ".tf files"
	if q.command.readsSuite() {
		holds, wanted = holdsSuite, suiteFile
	}
	var t tour
	var modules []string
	named := naming{}
	walk(ctx, root, func(dir string, files []string, err error) {
		if err != nil {
			t.visits = append(t.visits, visit{dir: dir, place: dir, results: problem("load", "Cannot read directory; modules below it were not checked")})
		}
		one := q
		one.path = dir
		if slices.ContainsFunc(files, holds) {
			v := one.checkOne(ctx, dir, nil)
			t.visits = append(t.visits, v)
			named.add(dir, v.read.suite.Module)
		}
		if q.command.readsSuite() && slices.ContainsFunc(files, holdsModule) {
			modules = append(modules, dir) // its suite may test another one
		}
	})
	var broken []visit
	t.bare, broken = q.untested(modules, named)
	t.visits = append(t.visits, broken...)
	if ctx.Err() != nil {
		t.visits = append(t.visits, visit{dir: root, place: root, results: problem("interrupted", "Interrupted; the remaining modules were not checked")})
	}
	if len(t.visits) == 0 {
		none := diagnostic.New(diagnostic.Unknown, "no_modules", q.command.name, fmt.Sprintf("No directory with %s found below %s", wanted, root), hcl.Range{})
		t.visits = []visit{{place: root, results: []diagnostic.Result{none}}}
	}
	return t
}

// naming tells which modules the suites of a tree name: all of a directory, or
// only a file in it.
type naming map[string]bool

func (n naming) add(dir, module string) {
	if module == "" {
		module = dir // the suite could not be read, and the run fails for that
	}
	n[resolve(module)] = true
	if info, err := os.Stat(module); err == nil && !info.IsDir() {
		if in := resolve(filepath.Dir(module)); !n[in] {
			n[in] = false
		}
	}
}

// untested keeps the directories that need a suite and that no suite names as its
// module. One that cannot be read is an error: nobody can tell whether it needs a
// suite.
func (q request) untested(dirs []string, named naming) (bare []string, broken []visit) {
	for _, dir := range dirs {
		whole, partly := named[resolve(dir)]
		if whole {
			continue
		}
		read, issues := q.load(dir)
		rules := false
		if read.module != nil {
			for _, v := range read.module.Variables {
				rules = rules || len(v.Rules) > 0
			}
		}
		switch {
		case len(issues) > 0 && diagnostic.ExitCode(issues) == 1:
			broken = append(broken, visit{dir: dir, place: dir, results: issues, read: read})
		case partly:
		case rules:
			bare = append(bare, dir)
		case len(issues) > 0:
			bare = append(bare, dir+" (has files that are not supported)")
		}
	}
	return bare, broken
}

// source returns the text that the checks judged, and none for a file that
// changed meanwhile.
func (t tour) source(name string) ([]byte, error) {
	for _, v := range t.visits {
		if text, ok := v.read.source[name]; ok {
			return text, nil
		}
	}
	return nil, errNoSource
}

func holdsSuite(name string) bool { return name == suiteFile }

// holdsModule matches the files contract.Load looks at. JSON files count: it
// reports them as unsupported, and skipping them here would hide that.
func holdsModule(name string) bool {
	return !strings.HasPrefix(name, ".") && (strings.HasSuffix(name, ".tf") || strings.HasSuffix(name, ".tf.json"))
}

// skipped directories hold copies that a tool made, or no modules at all.
var skipped = []string{".terraform", ".terragrunt-cache", ".git"}

// walk calls found for dir and each directory below it, in name order. An error
// means modules may be out of sight. It follows a link only when dir is one.
// A directory in the place of a suite counts as a file too: that suite cannot be
// read, as in a check of the one module.
func walk(ctx context.Context, dir string, found func(dir string, files []string, err error)) {
	if ctx.Err() != nil {
		return
	}
	entries, err := os.ReadDir(dir)
	var files, dirs []string
	for _, e := range entries {
		if !e.IsDir() || holdsSuite(e.Name()) {
			files = append(files, e.Name())
		}
		if e.IsDir() && !slices.Contains(skipped, e.Name()) {
			dirs = append(dirs, e.Name())
		}
	}
	found(dir, files, err)
	for _, name := range dirs {
		walk(ctx, disk.Join(dir, name), found)
	}
}

// outcome is a finished run, ready for any format.
type outcome struct {
	results  []diagnostic.Result
	known    []bool   // parallel to results; nil without a baseline
	modules  []string // counts and names for a tree
	baseline []string
}

const nothingToCheck = "with nothing to check"

// collect joins the visits into one report. A subject names its module. Beside a
// module that was checked, an idle one is named in the notes instead of deciding
// the exit code.
func collect(t tour, known [][]bool) outcome {
	var o outcome
	var idle []string
	tally := map[string]int{}
	total := 0
	checked := slices.ContainsFunc(t.visits, func(v visit) bool { return !v.idle })
	for i, v := range t.visits {
		one := outcome{results: slices.Clone(v.results)}
		if known != nil {
			one.known = known[i]
		}
		word := one.worst()
		if v.idle {
			word = nothingToCheck
			idle = append(idle, v.dir)
		}
		tally[word]++
		if v.dir != "" {
			total++
			for j := range one.results {
				one.results[j].Subject = v.dir + " " + one.results[j].Subject
			}
		}
		if v.idle && checked {
			continue
		}
		o.results = append(o.results, one.results...)
		o.known = append(o.known, one.known...)
	}
	if total == 0 && len(t.bare) == 0 {
		return o
	}
	parts := []string{fmt.Sprintf("%d total", total)}
	for _, word := range []string{"passed", "known", "failed", "error", "unknown", nothingToCheck} {
		if total > 0 && tally[word] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", tally[word], word))
		}
	}
	line := "Modules: " + strings.Join(parts, ", ")
	if len(t.bare) > 0 {
		line += fmt.Sprintf("; %d more without a suite", len(t.bare))
	}
	o.modules = []string{line}
	if len(idle) > 0 {
		o.modules = append(o.modules, "Nothing to check: "+strings.Join(idle, ", "))
	}
	if len(t.bare) > 0 {
		o.modules = append(o.modules, "Validations without a suite: "+strings.Join(t.bare, ", "))
	}
	return o
}

func (o outcome) worst() string {
	open, known := o.split()
	has := func(s diagnostic.Status) bool {
		return slices.ContainsFunc(open, func(r diagnostic.Result) bool { return r.Status == s })
	}
	switch {
	case has(diagnostic.Fail):
		return "failed"
	case has(diagnostic.Error):
		return "error"
	case o.exitCode() != 0:
		return "unknown"
	case len(known) > 0:
		return "known"
	}
	return "passed"
}

// split separates the results that decide the exit code from known failures.
func (o outcome) split() (open, known []diagnostic.Result) {
	if o.known == nil {
		return o.results, nil
	}
	for i, r := range o.results {
		if o.known[i] {
			known = append(known, r)
		} else {
			open = append(open, r)
		}
	}
	return open, known
}

func (o outcome) exitCode() int {
	open, known := o.split()
	if len(open) == 0 && len(known) > 0 {
		return 0
	}
	return diagnostic.ExitCode(open)
}
