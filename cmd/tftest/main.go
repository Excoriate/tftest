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
	code := cli.Run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}
