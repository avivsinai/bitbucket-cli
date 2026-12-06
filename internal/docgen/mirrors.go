package docgen

import (
	"fmt"
	"os"
)

// SkillDir is the canonical skill directory. SkillMirrors are committed
// copies of it that agent harnesses load from fixed paths.
const SkillDir = "skills/bkt"

var SkillMirrors = []string{".claude/skills/bkt", ".agents/skills/bkt"}

// SyncMirrors replaces each mirror directory with a copy of src.
func SyncMirrors(src string, mirrors []string) error {
	info, err := os.Stat(src)
	if err != nil {
		return fmt.Errorf("skill source: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("skill source %s is not a directory", src)
	}
	for _, mirror := range mirrors {
		if err := os.RemoveAll(mirror); err != nil {
			return fmt.Errorf("remove %s: %w", mirror, err)
		}
		if err := os.CopyFS(mirror, os.DirFS(src)); err != nil {
			return fmt.Errorf("copy %s to %s: %w", src, mirror, err)
		}
	}
	return nil
}
