package scenario

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/gruntwork-io/terratest/modules/teststructure/v2"
	"github.com/stretchr/testify/require"
)

func TestCopyTerraformDirUnderHiddenParent(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".cache", "checkout")
	module := filepath.Join(root, "example")
	require.NoError(t, os.MkdirAll(module, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(module, "main.tf"), nil, 0600))
	require.NoError(t, os.WriteFile(filepath.Join(module, ".private"), nil, 0600))
	t.Setenv("TMPDIR", t.TempDir())
	t.Chdir(module)

	copied, err := copyTerraformDir(t, root, "example")
	require.NoError(t, err)
	require.True(t, filepath.IsAbs(copied))
	require.FileExists(t, filepath.Join(copied, "main.tf"))
	if teststructure.SkipStageEnvVarSet() {
		// With stage caching enabled, Terratest uses the original directory.
		require.FileExists(t, filepath.Join(copied, ".private"))
	} else {
		require.NoFileExists(t, filepath.Join(copied, ".private"))
	}
}
