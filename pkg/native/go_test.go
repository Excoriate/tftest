package native

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Excoriate/tftest/pkg/diagnostic"
)

func TestGoTestRequiresObservedCompletion(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GOWORK", "off")
	t.Setenv("GOPROXY", "off")
	for path, body := range map[string]string{
		"go.mod": "module example.com/adapter\n",
		"adapter_test.go": `package adapter
import "testing"
func TestPass(t *testing.T){}
func TestPassSuffix(t *testing.T){ t.Fatal("wrong test") }
func TestSkip(t *testing.T){ t.Skip() }
func TestFail(t *testing.T){ t.Fatal("intentional") }
`} {
		if err := os.WriteFile(filepath.Join(dir, path), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for name, status := range map[string]diagnostic.Status{"TestPass": diagnostic.Pass, "TestSkip": diagnostic.Unknown, "TestMissing": diagnostic.Unknown, "TestFail": diagnostic.Fail, "Test.*": diagnostic.Error, "": diagnostic.Error} {
		if r := GoTest(context.Background(), dir, name); len(r) != 1 || r[0].Status != status {
			t.Errorf("%s: %v", name, r)
		}
	}
}
