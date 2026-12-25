//go:build unix

package disk

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func put(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func holds(t *testing.T, path, want string) {
	t.Helper()
	if got, err := os.ReadFile(path); err != nil || string(got) != want {
		t.Fatalf("%s holds %q, %v; want %q", path, got, err, want)
	}
}

func onlyFiles(t *testing.T, dir string, want int) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != want {
		t.Fatalf("%d files, %v; want %d", len(entries), err, want)
	}
}

// steer walks from one real directory to the next, as the system does, and counts
// the steps below the last one that is there. It ends at a broken link.
func steer(path string) (at string, missing int, ok bool) {
	at = "."
	if filepath.IsAbs(path) {
		at = "/"
	}
	for _, step := range strings.Split(path, "/") {
		next := at + "/" + step
		link, linkErr := os.Readlink(next)
		info, err := os.Stat(next)
		switch {
		case step == "" || step == ".":
		case missing > 0 && step == "..":
			missing--
		case missing > 0:
			missing++
		case linkErr == nil && err != nil:
			return link, 0, false
		case err != nil || !info.IsDir():
			missing = 1
		default:
			if at, err = filepath.EvalSymlinks(next); err != nil {
				return "", 0, false
			}
		}
	}
	return at, missing, true
}

// The system is the judge: what filepath makes of the result is the place that the
// written path names, for every path of up to five steps.
func TestPathsAreReadAsTheSystemReadsThem(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := errors.Join(os.MkdirAll("real/in/deep", 0o700), os.MkdirAll("in", 0o700),
		os.Symlink("real/in", "link"), os.Symlink("../in", "real/up"), os.Symlink("nowhere", "dangling")); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{".", "in", "real", "real/in", "real/in/deep"} {
		put(t, dir+"/f", dir)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	same := func(a, b string) bool {
		x, errX := os.Lstat(a)
		y, errY := os.Lstat(b)
		return (errX != nil && errY != nil) || (errX == nil && errY == nil && os.SameFile(x, y))
	}
	exists := func(path string) bool { _, err := os.Stat(path); return err == nil }
	tried, moved := 0, 0
	var try func(path string, steps int)
	try = func(path string, steps int) {
		for _, step := range []string{"in", "link", "real", "up", "f", "..", ".", "dangling", "gone"} {
			next := path + step
			tried++
			to := Follow(next)
			if filepath.Clean(next) != filepath.Clean(to) {
				moved++
			} else if to != next {
				t.Fatalf("%s became %s for nothing", next, to)
			}
			dir, name, end := path, step, ""
			if step == "." || step == ".." {
				dir, name, end = next, "", "/." // the directory, not a link to it
			}
			if joined := Join(strings.TrimSuffix(path, "/"), step); path != "" && strings.Contains(next, "..") {
				at, missing, ok := steer(dir)
				right := !exists(joined) || missing == 1 && same(joined, at+"/f") // f/. is f
				if ok && missing == 0 {
					right = same(at+"/"+name+end, joined+end)
				}
				if !right {
					t.Fatalf("Join(%s, %s) is %s, another place than %s", path, step, joined, at)
				}
			}
			// A path that leads nowhere stays, and fails when it is opened.
			if _, err := os.Stat(next); err == nil && (!same(next+"/.", filepath.Clean(to)+"/.") || !same(filepath.Join(to, "f"), next+"/f")) {
				t.Fatalf("%s: filepath reads %s as another place", next, to)
			} else if err != nil {
				if _, err := os.Stat(to); err == nil {
					t.Fatalf("%s leads nowhere, %s does", next, to)
				}
			}
			if steps > 1 {
				try(next+"/", steps-1)
			}
		}
	}
	try("", 5)
	try(wd+"/", 3)
	if tried < 60000 || moved < 300 {
		t.Errorf("tried %d paths, %d of them misread by filepath", tried, moved)
	}
	if got := Join("real", wd+"/link/.."); !same(got, "real") {
		t.Errorf("an absolute name: %s", got)
	}
	for _, tt := range [][3]string{
		{"/", "gone-5a1/..", "/"}, {"/", "gone-5a1/a/../..", "/"}, {"/gone-5a1", "..", "/"},
		{"/", "..", "/"}, {"/", "gone-5a1/../in", "/in"}, {"", "gone-5a1/..", "."}, {".", "gone-5a1/..", "."},
	} {
		if got := Join(tt[0], tt[1]); got != tt[2] {
			t.Errorf("Join(%s, %s) is %s, want %s", tt[0], tt[1], got, tt[2])
		}
	}
}

func TestReplaceStopsWhenInterrupted(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s")
	put(t, path, "old")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Replace(ctx, path, []byte("old"), []byte("new")); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	holds(t, path, "old")
	onlyFiles(t, dir, 1)
}

func TestReplaceKeepsMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.yaml")
	put(t, path, "old")
	if err := os.Chmod(path, 0o664); err != nil {
		t.Fatal(err)
	}
	if err := Replace(t.Context(), path, []byte("old"), []byte("new")); err != nil {
		t.Fatal(err)
	}
	holds(t, path, "new")
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o664 {
		t.Errorf("mode is now %v", info.Mode())
	}
}

func TestReplaceFollowsSymlink(t *testing.T) {
	links, target := t.TempDir(), filepath.Join(t.TempDir(), "real.yaml")
	put(t, target, "old")
	link := filepath.Join(links, "s.yaml")
	if err := os.Symlink(target, link); err != nil {
		t.Skip(err)
	}
	if err := Replace(t.Context(), link, []byte("old"), []byte("new")); err != nil {
		t.Fatal(err)
	}
	holds(t, target, "new")
	if info, _ := os.Lstat(link); info.Mode()&os.ModeSymlink == 0 {
		t.Error("the link became a file")
	}
}

func TestReplaceRefusesOutsideEdit(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s.yaml")
	put(t, path, "edited elsewhere")
	if err := Replace(t.Context(), path, []byte("old"), []byte("new")); !errors.Is(err, ErrChanged) {
		t.Fatalf("got %v", err)
	}
	holds(t, path, "edited elsewhere")
	onlyFiles(t, dir, 1)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := Replace(t.Context(), path, []byte("old"), []byte("new")); !errors.Is(err, ErrChanged) {
		t.Fatalf("a removed file: %v", err)
	}
	onlyFiles(t, dir, 0)
}

// A second name for the old file still shows the old text, so the new text was
// never written over it in place.
func TestReplaceIsOneStep(t *testing.T) {
	dir := t.TempDir()
	path, other := filepath.Join(dir, "s.yaml"), filepath.Join(dir, "other")
	put(t, path, "old")
	if err := os.Link(path, other); err != nil {
		t.Skip(err)
	}
	if err := Replace(t.Context(), path, []byte("old"), []byte("new")); err != nil {
		t.Fatal(err)
	}
	holds(t, path, "new")
	holds(t, other, "old")
	onlyFiles(t, dir, 2)
}

func TestReplaceRespectsReadOnly(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write anything")
	}
	path := filepath.Join(t.TempDir(), "s.yaml")
	put(t, path, "old")
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}
	if err := Replace(t.Context(), path, []byte("old"), []byte("new")); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("got %v", err)
	}
	holds(t, path, "old")
}

func TestCreateNeverReplaces(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.yaml")
	if err := Create(path, []byte("mine")); err != nil {
		t.Fatal(err)
	}
	if err := Create(path, []byte("new")); !errors.Is(err, ErrAppeared) {
		t.Fatalf("got %v", err)
	}
	holds(t, path, "mine")
}

func TestReadTellsWhatIsThere(t *testing.T) {
	t.Chdir(t.TempDir())
	put(t, "file", "text")
	put(t, "none", "")
	for name, target := range map[string]string{"link": "file", "dangling": "nowhere", "below": "file/x", "loop": "loop", "to-dir": "dir", "to-pipe": "pipe"} {
		if err := os.Symlink(target, name); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(os.Mkdir("dir", 0o700), syscall.Mkfifo("pipe", 0o600)); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", "socket")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	for name, want := range map[string]error{
		"file": nil, "none": nil, "link": nil,
		"absent": fs.ErrNotExist, "absent/x": fs.ErrNotExist, "file/x": syscall.ENOTDIR, "dangling/x": fs.ErrNotExist,
		"dangling": ErrDangling, "below": ErrDangling, "loop": syscall.ELOOP,
		"dir": ErrNotRegular, "to-dir": ErrNotRegular, "pipe": ErrNotRegular, "to-pipe": ErrNotRegular,
		"socket": ErrNotRegular, os.DevNull: ErrNotRegular,
	} {
		read := make(chan error, 1)
		go func() { _, err := Read(name); read <- err }()
		select {
		case err := <-read:
			if !errors.Is(err, want) || (want == nil) != (err == nil) {
				t.Errorf("%s: %v, want %v", name, err, want)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("%s: still waiting", name)
		}
	}
	if data, _ := Read("link"); string(data) != "text" {
		t.Errorf("%q", data)
	}
}

func TestCheckForeseesReplaceAndCreate(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write anything")
	}
	t.Chdir(t.TempDir())
	if err := errors.Join(os.Mkdir("open", 0o700), os.Mkdir("closed", 0o700)); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"open", "closed"} {
		put(t, dir+"/file", "old")
		put(t, dir+"/fixed", "old")
		if err := os.Chmod(dir+"/fixed", 0o400); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod("closed", 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod("closed", 0o700) })
	for path, want := range map[string]bool{
		"open/file": true, "open/fixed": false, "open/new": true,
		"closed/file": false, "closed/fixed": false, "closed/new": false, "gone/new": false,
	} {
		err := Check(path)
		if (err == nil) != want {
			t.Errorf("%s: %v", path, err)
		}
		if data, readErr := os.ReadFile(path); readErr == nil && string(data) != "old" {
			t.Errorf("%s was changed", path)
		}
		if filepath.Base(path) == "new" {
			err = Create(path, []byte("new"))
		} else {
			err = Replace(t.Context(), path, []byte("old"), []byte("new"))
		}
		if (err == nil) != want {
			t.Errorf("%s: Check said %v, then %v", path, want, err)
		}
	}
	onlyFiles(t, "open", 3)
	onlyFiles(t, "closed", 2)
}

func TestUnchangedKeepsOnlyWhatWasReadTwice(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, name := range []string{"same.tf", "edited.tf", "removed.tf", "notes.txt"} {
		put(t, name, "old")
	}
	if err := syscall.Mkfifo("pipe.tf", 0o600); err != nil {
		t.Fatal(err)
	}
	texts := Sources(".")
	if len(texts) != 3 {
		t.Fatalf("%v", texts)
	}
	put(t, "edited.tf", "new")
	put(t, "added.tf", "new")
	if err := os.Remove("removed.tf"); err != nil {
		t.Fatal(err)
	}
	if got := Unchanged(texts); len(got) != 1 || string(got["same.tf"]) != "old" {
		t.Errorf("%v", got)
	}
	if one := Sources("same.tf"); len(one) != 1 || string(one["same.tf"]) != "old" {
		t.Errorf("%v", one)
	}
}
