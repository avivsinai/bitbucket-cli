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
	explicit := cmd.Flags().Changed("pr-template")
	if cmd.Flags().Changed("body") || cmd.Flags().Changed("description") {
		if explicit {
			return fmt.Errorf("--pr-template cannot be used with --body or --description")
		}
		return nil
	}
	if explicit && strings.TrimSpace(opts.PRTemplate) == "" {
		return fmt.Errorf("--pr-template requires a file name")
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
		selected, err = selectPRTemplate(templates, opts.PRTemplate)
		if err != nil {
			return err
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

func selectPRTemplate(templates []prTemplate, name string) (prTemplate, error) {
	name = filepath.ToSlash(name)
	var matches []string
	var selected prTemplate
	for _, item := range templates {
		if strings.Contains(name, "/") {
			if item.path == strings.TrimPrefix(name, "./") {
				return item, nil
			}
			continue
		}
		if path.Base(item.path) == name {
			selected = item
			matches = append(matches, fmt.Sprintf("%q", "./"+item.path))
		}
	}
	switch len(matches) {
	case 0:
		return prTemplate{}, fmt.Errorf("template %q not found on the local source branch", name)
	case 1:
		return selected, nil
	default:
		return prTemplate{}, fmt.Errorf("ambiguous template %q; specify a path: %s", name, strings.Join(matches, ", "))
	}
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
	args, err := splitEditorCommand(editor)
	if err != nil {
		return "", fmt.Errorf("parse VISUAL or EDITOR: %w", err)
	}
	cmd := exec.CommandContext(ctx, args[0], append(args[1:], file)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = ios.In, ios.Out, ios.ErrOut
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("edit description (check VISUAL or EDITOR): %w", err)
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

// Split quotes and escapes without executing shell expansions or operators.
func splitEditorCommand(command string) ([]string, error) {
	// Preserve existing unquoted executable paths containing spaces.
	if filepath.IsAbs(command) {
		if info, err := os.Stat(command); err == nil && !info.IsDir() {
			return []string{command}, nil
		}
	}
	var args []string
	var word strings.Builder
	var quote byte
	started := false
	for i := 0; i < len(command); i++ {
		c := command[i]
		switch {
		case quote == 0 && strings.ContainsRune(" \t\r\n", rune(c)):
			if started {
				args = append(args, word.String())
				word.Reset()
				started = false
			}
			continue
		case quote == 0 && (c == '\'' || c == '"'):
			quote = c
		case quote != 0 && c == quote:
			quote = 0
		case c == '\\' && quote != '\'':
			// Windows keeps backslashes literal except immediately before a
			// double quote. Pairs there encode one backslash, and an odd
			// final backslash escapes the quote.
			if runtime.GOOS == "windows" {
				start := i
				for i+1 < len(command) && command[i+1] == '\\' {
					i++
				}
				n := i - start + 1
				if i+1 < len(command) && command[i+1] == '"' {
					word.WriteString(command[start : start+n/2])
					if n%2 != 0 {
						word.WriteByte('"')
						i++
					}
				} else {
					word.WriteString(command[start : i+1])
				}
				break
			}
			if i+1 == len(command) {
				return nil, fmt.Errorf("trailing escape")
			}
			next := command[i+1]
			if quote == 0 || strings.ContainsRune("\\\"$`", rune(next)) {
				i++
				c = next
			}
			word.WriteByte(c)
		default:
			word.WriteByte(c)
		}
		started = true
	}
	if quote != 0 {
		return nil, fmt.Errorf("unterminated quote")
	}
	if started {
		args = append(args, word.String())
	}
	if len(args) == 0 || args[0] == "" {
		return nil, fmt.Errorf("empty editor command")
	}
	return args, nil
}
