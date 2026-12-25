package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// stuck gives a command that never gets its input, output or program.
var stuck = map[string]string{
	"inspect": "inspect -", "lint": "lint -", "boundaries": "boundaries -", "init": "init -",
	"property":    "property - --var name --min 1 --max 2",
	"test inputs": "test inputs --suite -", "coverage": "coverage --suite -", "mutate": "mutate --suite -",
	"suggest": "suggest --suite -", "computed": "computed --suite -", "generate": "generate --suite -",
	"compare": "compare --suite - --against m", "release": "release --suite - --against m",
	"import": "import -", "report": "report -",
	"test plan": "test plan --suite -", "verify": "verify --suite -",
}

func TestInterruptEndsEveryCommandThatReads(t *testing.T) {
	t.Chdir(t.TempDir())
	module(t, "m", goodSuite)
	for _, c := range commands {
		line, reads := stuck[c.name]
		if takesStdin := c.arg.source || c.arg.required || c.readsSuite() || c.versions || c.name == reportCmd; !c.screen && takesStdin != reads {
			t.Errorf("%s: reads stdin %v, tested %v", c.name, takesStdin, reads)
		}
		if !reads {
			continue
		}
		in, hold := io.Pipe()
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(20*time.Millisecond, cancel)
		var out, stderr strings.Builder
		start := time.Now()
		code := Run(ctx, strings.Fields(line), in, &out, &stderr)
		took := time.Since(start)
		_ = hold.Close()
		if code != 1 || !strings.Contains(out.String()+stderr.String(), "interrupted") || took > 5*time.Second {
			t.Errorf("%s: exit %d after %v\n%s%s", line, code, took, &out, &stderr)
		}
	}
}

type fullPipe struct{ release chan struct{} }

func (p fullPipe) Write(b []byte) (int, error) { <-p.release; return len(b), nil }

func TestInterruptEndsABlockedWrite(t *testing.T) {
	out := fullPipe{make(chan struct{})}
	defer close(out.release)
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(20*time.Millisecond, cancel)
	var stderr strings.Builder
	if code := Run(ctx, []string{"--help"}, nil, out, &stderr); code != 1 || !strings.Contains(stderr.String(), "interrupted") {
		t.Errorf("exit %d: %s", code, &stderr)
	}
}

func TestInterruptEndsABlockedError(t *testing.T) {
	stderr := fullPipe{make(chan struct{})}
	defer close(stderr.release)
	for _, args := range [][]string{{"help", "UNKNOWN"}, {"lint", "-"}, {"version"}} {
		in, hold := io.Pipe()
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(20*time.Millisecond, cancel)
		ended := make(chan int, 1)
		out := io.Discard
		if args[0] == "version" {
			out = stderr // both are full
		}
		go func() { ended <- Run(ctx, args, in, out, stderr) }()
		select {
		case code := <-ended:
			if code != 1 {
				t.Errorf("%v: exit %d", args, code)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("%v: still running", args)
		}
		_ = hold.Close()
	}
}

// A check that has ended must not pass when the interruption came first.
func TestCancelledCommandIsNeverASuccess(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Chdir("../..")
	watch(t, nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, c := range commands {
		if c.name == skillsCmd {
			continue
		}
		args := strings.Fields(c.example)[1:]
		if c.name == reportCmd {
			args = []string{"report"}
		}
		var stderr strings.Builder
		if code := Run(ctx, args, strings.NewReader(`{"results":[]}`), io.Discard, &stderr); code != 1 || stderr.Len() == 0 && c.check == nil {
			t.Errorf("%s: exit %d %s", c.name, code, &stderr)
		}
	}
}

func TestInterruptedRunLeavesTheBaselineAlone(t *testing.T) {
	t.Chdir(t.TempDir())
	module(t, "m", weakSuite)
	record(t, 1, "test", "inputs", "m")
	before, err := os.ReadFile("known.json")
	if err != nil {
		t.Fatal(err)
	}
	module(t, "m", goodSuite)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, path := range []string{"m", "m/..."} {
		if code := Run(ctx, []string{"test", "inputs", path, "--write-baseline", "known.json"}, nil, io.Discard, io.Discard); code != 1 {
			t.Errorf("%s: exit %d", path, code)
		}
	}
	if after, _ := os.ReadFile("known.json"); string(after) != string(before) {
		t.Error("an interrupted run replaced the baseline")
	}
	if left, _ := filepath.Glob(".tftest-*"); len(left) > 0 {
		t.Error(left)
	}
}

// Every command, and its help, with nobody reading what it says.
func TestInterruptEndsEveryCommandWithFullPipes(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // no engine
	t.Chdir("../..")
	lines := []string{"", "--help", "nonsense", "test", "test plan --nonsense", "verify --help", "test go --help", "tui --help", "tui examples/names"}
	for _, c := range commands {
		lines = append(lines, "help "+c.name)
		if c.name != skillsCmd {
			lines = append(lines, strings.TrimPrefix(c.example, "tftest "))
		}
	}
	for _, line := range lines {
		line, _, _ = strings.Cut(line, " | ")
		t.Run(line, func(t *testing.T) {
			t.Parallel()
			hold := fullPipe{make(chan struct{})}
			defer close(hold.release)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ended := make(chan int, 1)
			go func() { ended <- Run(ctx, strings.Fields(line), strings.NewReader(""), hold, hold) }()
			select {
			case code := <-ended:
				t.Fatalf("control: exit %d without a reader", code)
			case <-time.After(300 * time.Millisecond):
			}
			cancel()
			select {
			case code := <-ended:
				if code != 1 {
					t.Errorf("exit %d", code)
				}
			case <-time.After(5 * time.Second):
				t.Error("still running")
			}
		})
	}
}
