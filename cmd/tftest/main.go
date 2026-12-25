// Command tftest checks Terraform contracts offline and runs opt-in tests.
package main

import (
	"context"
	"os"
	"os/signal"

	"github.com/Excoriate/tftest/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	context.AfterFunc(ctx, stop) // a second Ctrl-C ends the process at once
	code := cli.RunTerminal(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr, cli.DetectTerminal(os.Stdin, os.Stdout, os.Getenv))
	stop()
	os.Exit(code)
}
