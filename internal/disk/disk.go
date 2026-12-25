// Package disk reads and replaces the files a person owns: a suite and a baseline.
package disk

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

var (
	ErrChanged    = errors.New("the file changed since it was read")
	ErrAppeared   = errors.New("the file exists now")
	ErrReadOnly   = errors.New("the file is not writable")
	ErrNotRegular = errors.New("it is not a regular file")
	ErrDangling   = errors.New("it is a link to a file that does not exist")
)

// Join is filepath.Join for paths that a person wrote: DIR/.. is the parent of
// what DIR is, also when DIR is a link. An absolute name stands for itself. Where
// DIR is not there, DIR/.. is nothing.
func Join(dir, name string) string {
	if filepath.IsAbs(name) {
		return Follow(name)
	}
	path := name
	if dir != "" {
		path = dir + string(filepath.Separator) + name
	}
	if strings.Contains(path, "..") {
		path = settle(path)
	}
	if misread(path) {
		return Follow(path)
	}
	return filepath.Clean(path)
}

// settle takes out STEP/.. where STEP is missing or a plain file. Such a step
// cannot lead elsewhere, as a link can, also when the link is broken.
func settle(path string) string {
	const sep = string(filepath.Separator)
	var kept []string
	for i, step := range strings.Split(path, sep) {
		last := len(kept) - 1
		switch {
		case step == "." || (step == "" && i > 0):
		case step == ".." && last >= 0 && kept[last] != "" && plain(strings.Join(kept, sep)):
			kept = kept[:last]
		default:
			kept = append(kept, step)
		}
	}
	if len(kept) == 1 && kept[0] == "" {
		return sep // the root, and not a path without steps
	}
	return strings.Join(kept, sep)
}

func plain(path string) bool {
	info, err := os.Lstat(path)
	if err != nil {
		return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
	}
	return info.Mode().IsRegular()
}

// Follow returns a path that package filepath reads as the system does. It stays
// as it was written, unless taking out ".." as text would lead elsewhere.
func Follow(path string) string {
	if !misread(path) {
		return path
	}
	parent, name := split(path)
	to, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return path // nothing is there, and opening it says so
	}
	return filepath.Join(to, name)
}

// misread reports whether filepath.Clean names another place. Only the directory
// counts: a link at the end is still a name in it.
func misread(path string) bool {
	if !strings.Contains(path, "..") {
		return false
	}
	parent, name := split(path)
	short := filepath.Clean(path)
	if name != "" {
		short = filepath.Dir(short)
	}
	there, err := os.Stat(parent)
	here, hereErr := os.Stat(short)
	if err != nil || hereErr != nil {
		return err == nil || hereErr == nil
	}
	return !os.SameFile(there, here)
}

// split leaves the directory as it was written. The name is empty when the path
// ends in a directory.
func split(path string) (dir, name string) {
	dir, name = filepath.Split(path)
	switch {
	case name == "" || name == "." || name == "..":
		return path, ""
	case dir == "":
		return ".", name
	}
	return dir, name
}

// Read reads a file that was found rather than named, so it never waits: opening
// a pipe would wait for a writer. Only a path with nothing at it, not even a link,
// gives fs.ErrNotExist or ENOTDIR.
func Read(path string) (data []byte, err error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		if _, linkErr := os.Lstat(path); linkErr == nil && (errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)) {
			return nil, ErrDangling
		}
		if info, statErr := os.Stat(path); statErr == nil && !info.Mode().IsRegular() {
			return nil, ErrNotRegular // a socket cannot even be opened
		}
		return nil, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, errors.Join(err, ErrNotRegular)
	}
	return io.ReadAll(f)
}

// Check says early whether Replace or Create can work. It leaves nothing behind.
func Check(path string) error {
	target, err := filepath.EvalSymlinks(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		target = path
	case err != nil:
		return Reason(err)
	default:
		if err := writable(target); err != nil {
			return err
		}
	}
	tmp, err := temporary(target)
	if err != nil {
		return Reason(err)
	}
	return Reason(errors.Join(tmp.Close(), os.Remove(tmp.Name())))
}

// writable asks for a permission that a rename does not need.
func writable(path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return ErrReadOnly
	}
	return f.Close()
}

func temporary(path string) (*os.File, error) {
	dir, name := split(path)
	return os.CreateTemp(dir, "."+name+".*")
}

// Replace swaps the contents of path from before to after in one step, so a
// reader or a crash never meets half a file. It keeps the file's mode, writes
// through a symlink, and refuses when the contents are no longer before or ctx has
// ended.
func Replace(ctx context.Context, path string, before, after []byte) (err error) {
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return ErrChanged
	}
	info, err := os.Stat(path)
	if err != nil {
		return ErrChanged
	}
	if !info.Mode().IsRegular() {
		return ErrNotRegular
	}
	if err := writable(path); err != nil {
		return err
	}
	tmp, err := temporary(path)
	if err != nil {
		return Reason(err)
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp.Name())
		}
	}()
	_, err = tmp.Write(after)
	if err = errors.Join(err, tmp.Chmod(info.Mode()), tmp.Sync(), tmp.Close()); err != nil {
		return Reason(err)
	}
	// Last, so that only an edit within the next instant could be missed.
	if now, readErr := Read(path); readErr != nil || !bytes.Equal(now, before) {
		return ErrChanged
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err = os.Rename(tmp.Name(), path); err != nil {
		return Reason(err)
	}
	return nil
}

// Create writes a new file and never touches an existing one.
func Create(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return ErrAppeared
	}
	if err != nil {
		return Reason(err)
	}
	_, err = f.Write(data)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		_ = os.Remove(path)
		return Reason(err)
	}
	return nil
}

// Reason drops the name of the file: it can be a temporary one, which means
// nothing to the person.
func Reason(err error) error {
	var p *fs.PathError
	if errors.As(err, &p) {
		return p.Err
	}
	var l *os.LinkError
	if errors.As(err, &l) {
		return l.Err
	}
	return err
}

// Sources reads the Terraform files of a module, by the names contract.Load gives
// them. Load does not hand out what it read. So call Sources before it and
// Unchanged after it: a text that both saw is the text that was judged.
func Sources(module string) map[string][]byte {
	names := []string{module}
	if entries, err := os.ReadDir(module); err == nil {
		names = names[:0]
		for _, e := range entries {
			if filepath.Ext(e.Name()) == ".tf" {
				names = append(names, Join(module, e.Name()))
			}
		}
	}
	texts := map[string][]byte{}
	for _, name := range names {
		if text, err := Read(name); err == nil {
			texts[name] = text
		}
	}
	return texts
}

// Unchanged keeps the texts that are still in their files.
func Unchanged(texts map[string][]byte) map[string][]byte {
	same := map[string][]byte{}
	for name, text := range texts {
		if now, err := Read(name); err == nil && bytes.Equal(now, text) {
			same[name] = text
		}
	}
	return same
}
