//go:build darwin || linux

package tui_test

import (
	"testing"

	"github.com/Excoriate/tftest/internal/cli"
	"github.com/Excoriate/tftest/internal/tui"
	"golang.org/x/sys/unix"
)

func TestDetectTerminalReadsBothSizes(t *testing.T) {
	screen, tty, err := tui.OpenPTY()
	if err != nil {
		t.Skip("no pseudo-terminal here: ", err)
	}
	defer screen.Close()
	defer tty.Close()
	if err := unix.IoctlSetWinsize(int(tty.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 37, Col: 91}); err != nil {
		t.Fatal(err)
	}
	got := cli.DetectTerminal(tty, tty, func(string) string { return "" })
	if want := (cli.Terminal{Input: true, Output: true, Color: true, Width: 91, Height: 37}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}
