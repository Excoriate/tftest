//go:build !unix

package native

import "os/exec"

func stopTogether(*exec.Cmd) {}
