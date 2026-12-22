package diagnostic

import "testing"

func TestExitCode(t *testing.T) {
	for _, tc := range []struct {
		statuses []Status
		code     int
	}{
		{nil, 2}, {[]Status{Pass}, 0}, {[]Status{Unknown, Pass}, 2}, {[]Status{Unknown, Fail}, 1}, {[]Status{Error, Unknown}, 1}, {[]Status{"unrecognized"}, 1},
	} {
		var results []Result
		for _, s := range tc.statuses {
			results = append(results, Result{Status: s})
		}
		if got := ExitCode(results); got != tc.code {
			t.Errorf("%v: got %d", tc, got)
		}
	}
}
