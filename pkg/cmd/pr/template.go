package pr

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/avivsinai/bitbucket-cli/pkg/cmdutil"
	"github.com/avivsinai/bitbucket-cli/pkg/iostreams"
)

type prTemplate struct {
	path string
	blob string
}

func resolveCreateDescription(cmd *cobra.Command, f *cmdutil.Factory, opts *createOptions) error {
	output, err := cmdutil.ResolveOutputSettings(cmd)
	if err != nil {
		return err
	}
	explicit := cmd.Flags().Changed("template") && !strings.Contains(opts.PRTemplate, "{{")
	if cmd.Flags().Changed("body") || cmd.Flags().Changed("description") {
		if explicit {
			return fmt.Errorf("--template cannot be used with --body or --description")
		}
		return nil
	}
	if explicit && strings.TrimSpace(opts.PRTemplate) == "" {
		return fmt.Errorf("--template requires a file name")
	}
	ios, err := f.Streams()
	if err != nil {
		return err
	}
	interactive := ios.CanPrompt() && ios.IsStdoutTTY() && os.Getenv("CI") == "" && output.Format == "" && output.Template == ""
	if !interactive && !explicit {
		return nil
	}

	templates, err := discoverPRTemplates(cmd.Context(), opts.Source)
	if err != nil {
		return err
	}
	var selected prTemplate
	if explicit {
		for _, item := range templates {
			if item.path == opts.PRTemplate || path.Base(item.path) == opts.PRTemplate {
				selected = item
				break
			}
		}
		if selected.blob == "" {
			return fmt.Errorf("template %q not found on the local source branch", opts.PRTemplate)
		}
	} else {
		if len(templates) == 0 {
			return nil
		}
		var menu strings.Builder
		for i, item := range templates {
			fmt.Fprintf(&menu, "%d. %q\n", i+1, item.path)
		}
		menu.WriteString("0. Open a blank pull request\nChoose a template")
		choice, err := f.Prompt().Input(menu.String(), "1")
		if err != nil {
			return fmt.Errorf("choose template: %w", err)
		}
		n, err := strconv.Atoi(choice)
		if err != nil || n < 0 || n > len(templates) {
			return fmt.Errorf("invalid template choice %q", choice)
		}
		if n == 0 {
			return nil
		}
		selected = templates[n-1]
	}
	body, err := runGitOutput(cmd.Context(), "cat-file", "blob", selected.blob)
	if err != nil {
		return fmt.Errorf("read template %s: %w", selected.path, err)
	}
	if interactive {
		body, err = editPRTemplate(cmd.Context(), ios, body)
		if err != nil {
			return err
		}
	}
	opts.Description = body
	return nil
}

// Read regular blobs only, so a checkout symlink or uncommitted edit cannot
// supply the description. Use repository-relative paths even in subdirectories.
func discoverPRTemplates(ctx context.Context, source string) ([]prTemplate, error) {
	ref := "HEAD"
	if source != "" {
		ref = "refs/heads/" + strings.TrimPrefix(source, "refs/heads/")
	}
	defaults := []string{".bitbucket/pull_request_template.md", ".bitbucket/PULL_REQUEST_TEMPLATE.md", "pull_request_template.md", "PULL_REQUEST_TEMPLATE.md", "docs/pull_request_template.md", "docs/PULL_REQUEST_TEMPLATE.md"}
	const upper = ".bitbucket/PULL_REQUEST_TEMPLATE"
	const lower = ".bitbucket/pull_request_template"
	args := []string{"--literal-pathspecs", "ls-tree", "--full-tree", "-r", "-z", ref, "--", upper, lower}
	tree, err := runGitOutput(ctx, append(args, defaults...)...)
	if err != nil {
		// An explicit source can refer to a branch unavailable locally.
		return nil, ctx.Err()
	}
	blobs := make(map[string]string)
	var named []prTemplate
	for entry := range strings.SplitSeq(tree, "\x00") {
		meta, file, ok := strings.Cut(entry, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 3 || (fields[0] != "100644" && fields[0] != "100755") {
			continue
		}
		dir := path.Dir(file)
		if dir == upper || dir == lower {
			if strings.EqualFold(path.Ext(file), ".md") {
				named = append(named, prTemplate{file, fields[2]})
			}
		} else {
			blobs[file] = fields[2]
		}
	}
	var templates []prTemplate
	for _, file := range defaults {
		if id, ok := blobs[file]; ok {
			templates = append(templates, prTemplate{file, id})
		}
	}
	return append(templates, named...), nil
}

func editPRTemplate(ctx context.Context, ios *iostreams.IOStreams, body string) (string, error) {
	dir, err := os.MkdirTemp("", "bkt-pr-*")
	if err != nil {
		return "", fmt.Errorf("create template directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	file := filepath.Join(dir, "description.md")
	if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
		return "", fmt.Errorf("write template: %w", err)
	}
	editor := os.Getenv("VISUAL")
	if editor == "" {
		editor = os.Getenv("EDITOR")
	}
	if editor == "" {
		editor = "vi"
		if runtime.GOOS == "windows" {
			editor = "notepad.exe"
		}
	}
	cmd := exec.CommandContext(ctx, editor, file)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = ios.In, ios.Out, ios.ErrOut
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("edit description (set VISUAL or EDITOR to an executable): %w", err)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return "", fmt.Errorf("read edited description: %w", err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return "", fmt.Errorf("empty description, pull request creation cancelled")
	}
	return string(data), nil
}
