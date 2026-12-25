package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBackupNeedsAnExistingDatabase(t *testing.T) {
	dir := t.TempDir()
	if err := run([]string{"backup", "-data", filepath.Join(dir, "typo"), filepath.Join(dir, "b.db")}); err == nil {
		t.Fatal("an empty backup was reported as success")
	}
	if files, _ := os.ReadDir(dir); len(files) != 0 {
		t.Fatalf("created %v", files)
	}
}
