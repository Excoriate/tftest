package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"time"

	"github.com/Excoriate/tftest/pkg/contract"
)

// grace lets a command that notices the interruption finish its own report, and
// lets a file being replaced land.
const grace = 250 * time.Millisecond

var errInterrupted = errors.New("interrupted; there is no complete result")

// await returns what work returns, or false when the context ends first. The work
// cannot be stopped, so it is left behind.
func await[T any](ctx context.Context, work func() T) (T, bool) {
	done := make(chan T, 1)
	go func() { done <- work() }()
	select {
	case v := <-done:
		return v, true
	case <-ctx.Done():
	}
	select {
	case v := <-done:
		return v, true
	case <-time.After(grace):
		var none T
		return none, false
	}
}

// ending is a command that has run, before anyone has seen it. Evaluation, a read
// of stdin and a write to a full pipe cannot be stopped. So a command writes to
// memory, and an interruption ends it at once and never as a success.
type ending struct {
	code        int
	out, stderr bytes.Buffer
	save        func(context.Context) error // changes a file, once the report was delivered
}

// deliver shows what the command wrote and then saves. When the report does not
// arrive, or the interruption comes first, nothing is saved. When saving fails,
// the file is as it was and the exit code is 1.
func (e *ending) deliver(ctx context.Context, out, stderr io.Writer) int {
	err, ended := await(ctx, func() error {
		_, err := e.out.WriteTo(out)
		return err
	})
	if !ended {
		return interrupted(ctx, stderr, 0)
	}
	noteErr, ended := await(ctx, func() error {
		if err != nil {
			complain(stderr, err)
		}
		_, err := e.stderr.WriteTo(stderr)
		return err
	})
	if !ended || err != nil || noteErr != nil {
		return 1 // if stderr is full or broken, nobody can be told
	}
	if e.save == nil || ctx.Err() != nil {
		return interrupted(ctx, stderr, e.code)
	}
	if err := e.save(ctx); err != nil {
		if ctx.Err() != nil {
			return interrupted(ctx, stderr, 0)
		}
		_, _ = await(ctx, func() error { complain(stderr, err); return nil })
		return 1
	}
	return e.code // an interruption from here on comes too late
}

// interrupted turns any other ending into an error once the context has ended.
func interrupted(ctx context.Context, stderr io.Writer, code int) int {
	if code == 1 || ctx.Err() == nil {
		return code
	}
	_, _ = await(ctx, func() error { complain(stderr, errInterrupted); return nil })
	return 1
}

// awaitSuite is readSuite for the commands that must not be left behind once they
// have started a program.
func (q request) awaitSuite(ctx context.Context, in io.Reader) (contract.Suite, error) {
	type read struct {
		s   contract.Suite
		err error
	}
	r, ended := await(ctx, func() read {
		s, err := q.readSuite(in)
		return read{s, err}
	})
	if !ended {
		return contract.Suite{}, errInterrupted
	}
	return r.s, r.err
}
