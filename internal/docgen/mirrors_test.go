package docgen

import (
	"os"
	"path/filepath"
	"testing"
)

// Regression: regenerating the canonical rules left the mirrors stale and
// CI's check-skills failed (#428).
func TestSyncMirrorsReplacesStaleMirror(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "skills", "bkt")
	mirror := filepath.Join(dir, ".claude", "skills", "bkt")
	for path, body := range map[string]string{
		filepath.Join(src, "rules", "pr.md"):      "new",
		filepath.Join(mirror, "rules", "pr.md"):   "old",
		filepath.Join(mirror, "rules", "gone.md"): "removed upstream",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if err := SyncMirrors(src, []string{mirror}); err != nil {
		t.Fatalf("SyncMirrors: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(mirror, "rules", "pr.md")); err != nil || string(got) != "new" {
		t.Fatalf("mirror pr.md = %q, %v; want new", got, err)
	}
	if _, err := os.Stat(filepath.Join(mirror, "rules", "gone.md")); !os.IsNotExist(err) {
		t.Fatalf("stale mirror file still exists: %v", err)
	}
}
