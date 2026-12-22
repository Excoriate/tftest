// Run from the repository root with: go run ./examples/sdk
package main

import (
	"fmt"
	"os"

	"github.com/Excoriate/tftest/pkg/contract"
	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/Excoriate/tftest/pkg/report"
	"github.com/zclconf/go-cty/cty"
)

func main() {
	m, results := contract.Load("examples/names")
	if len(results) == 0 {
		cases := contract.Suite{Cases: []contract.Case{
			{Variable: "name", Value: cty.StringVal("dev"), Accept: true},
			{Variable: "name", Value: cty.StringVal("DEV"), Message: "Use lowercase letters."},
		}}
		results = contract.TestInputs(m, cases)
	}
	if err := report.Write(os.Stdout, "text", results); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(diagnostic.ExitCode(results))
}
