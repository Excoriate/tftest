package native

import (
	"bytes"
	"context"
	"encoding/json"
	"os/exec"
	"regexp"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2"
)

var testName = regexp.MustCompile(`^Test[A-Z0-9_][a-zA-Z0-9_]*$`)

// GoTest delegates to one named test in a trusted Go package. Package
// initialization, TestMain and the test itself run with the caller's access.
func GoTest(ctx context.Context, dir, name string) []diagnostic.Result {
	result := func(status diagnostic.Status, message string) []diagnostic.Result {
		return []diagnostic.Result{diagnostic.New(status, "go", name, message, hcl.Range{})}
	}
	if !testName.MatchString(name) {
		return result(diagnostic.Error, "Use --run with a single top-level name such as TestPlan")
	}
	cmd := exec.CommandContext(ctx, "go", "test", "-json", "-count=1", "-mod=readonly")
	// Anchor the allowlisted identifier so similarly named tests never run.
	cmd.Args = append(cmd.Args, "-run", "^"+regexp.QuoteMeta(name)+"$", ".")
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "GOFLAGS=")
	data, err := cmd.Output()
	status := ""
	dec := json.NewDecoder(bytes.NewReader(data))
	for dec.More() {
		var ev struct{ Test, Action string }
		if dec.Decode(&ev) != nil {
			return result(diagnostic.Error, "Invalid go test event stream")
		}
		if ev.Test == name {
			status = ev.Action
		}
	}
	switch {
	case status == "fail":
		return result(diagnostic.Fail, "Go test failed; run go test directly to see logs")
	case err != nil:
		return result(diagnostic.Error, "Go command failed; check the package and toolchain")
	case status == "pass":
		return result(diagnostic.Pass, "Go test passed")
	default:
		return result(diagnostic.Unknown, "No completed test; check the name and skip conditions")
	}
}
