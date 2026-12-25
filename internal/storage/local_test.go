package storage

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalStorageUsageAndClear(t *testing.T) {
	dir := t.TempDir()
	store := NewLocalStorage(dir)
	if _, err := store.Save(context.Background(), "doc-1", strings.NewReader("hello"), "document"); err != nil {
		t.Fatal(err)
	}

	bytes, files, err := store.Usage()
	if err != nil {
		t.Fatal(err)
	}
	if files != 1 || bytes != 5 {
		t.Fatalf("usage = %d bytes, %d files", bytes, files)
	}

	if err := store.Clear(); err != nil {
		t.Fatal(err)
	}
	bytes, files, err = store.Usage()
	if err != nil {
		t.Fatal(err)
	}
	if files != 0 || bytes != 0 {
		t.Fatalf("after clear usage = %d bytes, %d files", bytes, files)
	}
	if _, err := os.Stat(filepath.Join(dir, "documents", "doc-1")); !os.IsNotExist(err) {
		t.Fatal("expected cleared file to be gone")
	}
}
