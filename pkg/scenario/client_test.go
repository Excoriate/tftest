package scenario

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNewWithOptionsInitializesStages(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "main.tf"), nil, 0600))
	s, err := NewWithOptions(t, dir, WithVars(map[string]any{"name": "fixture-value"}))
	require.NoError(t, err)
	require.NotNil(t, s.Stg)
	require.Equal(t, "fixture-value", s.GetTerraformOptions().Vars["name"])
}

func TestWithEnvVars(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "main.tf"), nil, 0600))
	env := map[string]string{"TF_VAR_region": "example"}
	s, err := NewWithOptions(t, dir, WithEnvVars(env))
	require.NoError(t, err)
	require.Equal(t, env, s.GetTerraformOptions().EnvVars)
}
