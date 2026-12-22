package terratestopts_test

import (
	"testing"

	"github.com/Excoriate/tftest/pkg/terratestopts"
	"github.com/gruntwork-io/terratest/modules/terraform/v2"
	"github.com/stretchr/testify/require"
)

func TestAddVars(t *testing.T) {
	opts := &terraform.Options{}
	require.Same(t, opts, terratestopts.AddVars(opts, map[string]any{"first": 1, "second": 2}))
	terratestopts.AddVars(opts, map[string]any{"second": 3})
	require.Equal(t, map[string]any{"first": 1, "second": 3}, opts.Vars)
}

func TestAddEnvVars(t *testing.T) {
	opts := &terraform.Options{}
	require.Same(t, opts, terratestopts.AddEnvVars(opts, map[string]string{"ONE": "a", "TWO": "b"}))
	terratestopts.AddEnvVars(opts, map[string]string{"TWO": "c"})
	require.Equal(t, map[string]string{"ONE": "a", "TWO": "c"}, opts.EnvVars)
}
