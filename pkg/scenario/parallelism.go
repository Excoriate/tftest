package scenario

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/Excoriate/tftest/pkg/tfdir"
	"github.com/gruntwork-io/terratest/modules/teststructure/v2"
)

// SetupTerraformDirForParallelism sets up the Terraform directory for parallelism by copying
// the specified Terraform directory to a temporary directory. This ensures that parallel tests
// do not interfere with each other.
//
// Parameters:
//   - t: The testing instance. This parameter is required.
//   - tfDir: The path to the Terraform directory. This parameter is required.
//
// Returns:
//   - string: The path to the temporary directory containing the copied Terraform directory.
//   - error: An error if the setup fails.
//
// Example:
//
//	tempDir, err := SetupTerraformDirForParallelism(t, "/path/to/terraform/dir")
//	if err != nil {
//	    t.Fatalf("Error setting up Terraform directory for parallelism: %v", err)
//	}
//	fmt.Printf("Temporary Terraform directory: %s\n", tempDir)
func SetupTerraformDirForParallelism(t *testing.T, tfDir string) (string, error) {
	if t == nil {
		return "", fmt.Errorf("t is required")
	}

	if tfDir == "" {
		return "", fmt.Errorf("tfDir is required")
	}

	testDirRelPathFromGitRepo, gitRepoRoot, err := tfdir.GetRelativePathFromGitRepo(tfDir, t)
	if err != nil {
		return "", fmt.Errorf("failed to resolve test directory: %v", err)
	}

	return copyTerraformDir(t, gitRepoRoot, testDirRelPathFromGitRepo)
}

func copyTerraformDir(t *testing.T, root, module string) (string, error) {
	// Terratest checks every component of the source path for hidden folders.
	// A relative root keeps a parent such as .cache out of that filter.
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	relativeRoot, err := filepath.Rel(cwd, root)
	if err != nil {
		return "", err
	}
	return filepath.Abs(teststructure.CopyTerraformFolderToTemp(t, relativeRoot, module))
}
