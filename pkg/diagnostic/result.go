// Package diagnostic defines the outcomes shared by the TFTest SDK and CLI.
package diagnostic

import "github.com/hashicorp/hcl/v2"

type Status string

const (
	Pass    Status = "PASS"
	Fail    Status = "FAIL"
	Error   Status = "ERROR"
	Unknown Status = "UNKNOWN"
)

// Result describes a single observation. Range locations are one-based; ends
// are exclusive. A zero range denotes a check without a source location.
type Result struct {
	Status  Status    `json:"status"`
	Code    string    `json:"code"`
	Subject string    `json:"subject"`
	Message string    `json:"message"`
	Range   hcl.Range `json:"range"`
}

func New(status Status, code, subject, message string, at hcl.Range) Result {
	return Result{Status: status, Code: code, Subject: subject, Message: message, Range: at}
}

// ExitCode distinguishes incomplete evidence from a definite failure.
func ExitCode(results []Result) int {
	if len(results) == 0 {
		return 2
	}
	code := 0
	for _, r := range results {
		switch r.Status {
		case Pass:
		case Unknown:
			code = 2
		default:
			return 1
		}
	}
	return code
}
