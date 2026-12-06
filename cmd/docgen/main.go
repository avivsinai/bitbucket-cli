// Command docgen generates skill rule files from the bkt Cobra command tree
// and copies the skill directory to its committed mirrors.
//
// Usage:
//
//	go run ./cmd/docgen              # regenerate skills/bkt/rules and sync mirrors
//	go run ./cmd/docgen -sync-only   # only sync mirrors (after a hand edit)
//	go run ./cmd/docgen -o DIR       # generate into DIR only (freshness checks)
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/avivsinai/bitbucket-cli/internal/docgen"
	"github.com/avivsinai/bitbucket-cli/pkg/cmd/root"
	"github.com/avivsinai/bitbucket-cli/pkg/cmdutil"
	"github.com/avivsinai/bitbucket-cli/pkg/iostreams"
)

func main() {
	canonicalRules := filepath.Join(docgen.SkillDir, "rules")
	outDir := flag.String("o", canonicalRules, "Output directory for generated rule files")
	syncOnly := flag.Bool("sync-only", false, "Only copy "+docgen.SkillDir+" to its mirrors")
	flag.Parse()

	if !*syncOnly {
		if err := generate(*outDir); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Fprintf(os.Stderr, "Generated skill rules in %s\n", *outDir)
	}

	// The mirrors are copies of the canonical skill, so they follow every
	// write to it; output elsewhere (a freshness check) leaves them alone.
	if *syncOnly || filepath.Clean(*outDir) == canonicalRules {
		if err := docgen.SyncMirrors(docgen.SkillDir, docgen.SkillMirrors); err != nil {
			fmt.Fprintf(os.Stderr, "sync mirrors: %v\n", err)
			os.Exit(1)
		}
		fmt.Fprintf(os.Stderr, "Synced %s to %s\n", docgen.SkillDir, strings.Join(docgen.SkillMirrors, ", "))
	}
}

func generate(outDir string) error {
	f := &cmdutil.Factory{
		ExecutableName: "bkt",
		IOStreams: &iostreams.IOStreams{
			In:     io.NopCloser(strings.NewReader("")),
			Out:    io.Discard,
			ErrOut: io.Discard,
		},
	}

	rootCmd, err := root.NewCmdRoot(f)
	if err != nil {
		return fmt.Errorf("build command tree: %w", err)
	}
	if err := docgen.GenerateAll(rootCmd, "bkt", outDir); err != nil {
		return fmt.Errorf("generate: %w", err)
	}
	return nil
}
