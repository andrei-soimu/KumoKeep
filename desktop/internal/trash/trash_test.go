package trash

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMove(t *testing.T) {
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	dir := t.TempDir()
	for i := 0; i < 2; i++ {
		f := filepath.Join(dir, "a b.txt")
		os.WriteFile(f, []byte("x"), 0o600)
		if err := Move(f); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(f); !os.IsNotExist(err) {
			t.Fatal("still there")
		}
	}
	trash := filepath.Join(data, "Trash")
	if _, err := os.Stat(filepath.Join(trash, "files", "a b.txt")); err != nil {
		// Different filesystems (tmpfs vs home): falls back to the top dir trash.
		t.Skip("temp dir and data dir are on different filesystems")
	}
	if _, err := os.Stat(filepath.Join(trash, "files", "a b.2.txt")); err != nil {
		t.Fatal("second copy not numbered")
	}
	info, _ := os.ReadFile(filepath.Join(trash, "info", "a b.txt.trashinfo"))
	if !strings.Contains(string(info), "Path="+filepath.ToSlash(dir)+"/a%20b.txt") || !strings.Contains(string(info), "DeletionDate=") {
		t.Fatalf("info: %s", info)
	}
}
