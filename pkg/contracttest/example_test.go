package contracttest_test

import (
	"regexp"
	"testing"

	"github.com/Excoriate/tftest/pkg/contracttest"
)

// Name it TestInputs in your own _test.go file.
func testInputs(t *testing.T) {
	module := contracttest.Load(t, "testdata/module")
	contracttest.Run(t, module,
		contracttest.Accept("name", "api"),
		contracttest.Reject("name", "ab", contracttest.Message("Use at least three characters.")),
		contracttest.Accept("replicas", 1),
		contracttest.Reject("replicas", 1, contracttest.Given("environment", "prod")),
	)
}

// Name it FuzzCode in your own _test.go file.
func fuzzCode(f *testing.F) {
	module := contracttest.Load(f, "testdata/module")
	consumer := regexp.MustCompile(`\A[a-z]{1,8}\z`)
	contracttest.FuzzString(f, module, "code", consumer.MatchString, "api", "API", "toolongname")
}

func Example() {
	// Run one case by name:
	//	go test -run 'TestInputs/replicas/reject/1$'
	// Search for a string the module and the consumer disagree on:
	//	go test -fuzz FuzzCode -fuzztime 30s -fuzzminimizetime 1x
}
