package cli

import (
	"context"
	"io"
	"os"

	"github.com/Excoriate/tftest/internal/disk"
	"github.com/Excoriate/tftest/internal/tui"
)

// showView is replaced in tests, which have no terminal.
var showView = tui.Run

// open starts the interactive view. Without both ends of a terminal it passes no
// files, and the view answers with the plain commands to use instead.
func (q request) open(ctx context.Context, in io.Reader, out io.Writer, term Terminal) (int, error) {
	opt := tui.Options{Path: q.path, Suite: disk.Follow(q.suite), Color: term.Color, OlderEngines: q.olderEngines}
	if term.Input && term.Output {
		opt.In, _ = in.(*os.File)
		opt.Out, _ = out.(*os.File)
	}
	if err := showView(ctx, opt); err != nil {
		return 1, err
	}
	return 0, nil
}
