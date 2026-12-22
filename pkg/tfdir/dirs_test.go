package tfdir

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGetRelativePathFromGitRepo(t *testing.T) {
	if _, err := os.Stat("../../.git"); os.IsNotExist(err) {
		t.Skip("requires a Git checkout")
	}
	wantRoot, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}

	relative, root, err := GetRelativePathFromGitRepo(".", t)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join("pkg", "tfdir"); relative != want || filepath.Clean(root) != wantRoot {
		t.Fatalf("got path %q and root %q, want %q and %q", relative, root, want, wantRoot)
	}
}
