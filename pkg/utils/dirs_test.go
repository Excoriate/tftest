package utils

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIsValidDirE(t *testing.T) {
	tempDir := t.TempDir()
	tempFilePath := filepath.Join(tempDir, "not-a-directory")
	if err := os.WriteFile(tempFilePath, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		path    string
		wantErr bool
	}{
		{"Valid Directory", tempDir, false},
		{"Invalid Path (File)", tempFilePath, true},
		{"Nonexistent Path", filepath.Join(tempDir, "nonexistent"), true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := IsValidDirE(tt.path)
			if (err != nil) != tt.wantErr {
				t.Errorf("IsValidDirE() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestDirExistAndHasContent(t *testing.T) {
	tempDir := t.TempDir()

	tests := []struct {
		name    string
		dirPath string
		wantErr bool
	}{
		{"Empty Path", "", true},
		{"Existing Directory", tempDir, false},
		{"Nonexistent Directory", filepath.Join(tempDir, "nonexistent"), true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := DirExistAndHasContent(tt.dirPath)
			if (err != nil) != tt.wantErr {
				t.Errorf("DirExistAndHasContent() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}
