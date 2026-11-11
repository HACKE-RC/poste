package localfs

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFailedReplacementPreservesTargetAndCleansTemporaryFile(t *testing.T) {
	directory := t.TempDir()
	target := filepath.Join(directory, "existing")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	original := filepath.Join(target, "original")
	if err := os.WriteFile(original, []byte("preserve me"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := AtomicWrite(target, ".replacement-*", []byte("replacement"), SyncData|SyncDirectory); err == nil {
		t.Fatal("replaced a nonempty directory with a file")
	}
	data, err := os.ReadFile(original)
	if err != nil || string(data) != "preserve me" {
		t.Fatalf("failed replacement damaged the target: %q, %v", data, err)
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "existing" {
		t.Fatalf("failed replacement leaked temporary files: %v", entries)
	}
}
