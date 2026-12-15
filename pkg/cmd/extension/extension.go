package extension

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/avivsinai/bitbucket-cli/pkg/cmdutil"
)

func validateExtensionName(name string) error {
	if name == "" {
		return fmt.Errorf("extension name is required")
	}
	if strings.Contains(name, "/") || strings.Contains(name, "\\") || strings.Contains(name, "..") {
		return fmt.Errorf("invalid extension name %q: must not contain path separators or '..'", name)
	}
	// "." names the extensions directory itself, and Windows drops trailing
	// dots and spaces from a path segment, so ". " names it there too.
	if strings.Trim(name, ". ") == "" {
		return fmt.Errorf("invalid extension name %q: must not be only dots or spaces", name)
	}
	return nil
}

func filterSensitiveEnv(entries []string, ignoreCase bool) []string {
	var filtered []string
	for _, entry := range entries {
		if key, _, ok := strings.Cut(entry, "="); ok {
			if ignoreCase {
				key = strings.ToUpper(key)
			}
			switch key {
			case "BKT_TOKEN", "BKT_EXTRA_HEADERS", "BKT_KEYRING_PASSPHRASE", "BKT_ALLOW_INSECURE_STORE":
				continue
			}
		}
		filtered = append(filtered, entry)
	}
	return filtered
}

// NewCmdExtension manages external bkt extensions.
func NewCmdExtension(f *cmdutil.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "extension",
		Short: "Manage bkt CLI extensions",
		Long: `Install, list, remove, and execute external bkt CLI extensions.

Extensions are Git repositories that contain an executable following the
bkt-<name> naming convention. Once installed, an extension can be invoked
directly through "bkt extension exec" or discovered with "bkt extension list".
Extensions work identically for both Bitbucket Cloud and Data Center contexts.`,
		Example: `  # Install an extension from a Git repository
  bkt extension install https://bitbucket.org/myteam/bkt-lint

  # List all installed extensions
  bkt extension list

  # Run an installed extension with arguments
  bkt extension exec lint --fix`,
	}

	cmd.AddCommand(newInstallCmd(f))
	cmd.AddCommand(newListCmd(f))
	cmd.AddCommand(newRemoveCmd(f))
	cmd.AddCommand(newExecCmd(f))

	return cmd
}

func newInstallCmd(f *cmdutil.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "install <repository>",
		Short: "Install an extension from a repository",
		Long: `Clone a Git repository into the bkt extensions directory and register it as
a CLI extension. The repository must contain an executable named bkt-<name>
at the top level or inside a bin/ subdirectory. The extension name is inferred
from the repository URL by stripping the optional "bkt-" prefix.

If the extension is already installed, the command returns an error. Remove it
first with "bkt extension remove" before reinstalling.`,
		Example: `  # Install from a full HTTPS URL
  bkt extension install https://bitbucket.org/myteam/bkt-lint

  # Install from an SSH URL
  bkt extension install git@bitbucket.org:myteam/bkt-deploy.git

  # Install from a GitHub repository
  bkt extension install https://github.com/user/bkt-formatter`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runExtensionInstall(cmd, f, args[0])
		},
	}
	return cmd
}

func newListCmd(f *cmdutil.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List installed extensions",
		Long: `Display all extensions currently installed in the bkt extensions directory.
Each entry shows the extension name and, when available, the relative path
to its executable. If no extensions are installed, a hint is printed
suggesting the install command.`,
		Example: `  # List all installed extensions
  bkt extension list

  # List using the short alias
  bkt extension ls

  # List in JSON format
  bkt extension list --json`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runExtensionList(cmd, f)
		},
	}
	return cmd
}

func newRemoveCmd(f *cmdutil.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "remove <name>",
		Aliases: []string{"rm"},
		Short:   "Remove an installed extension",
		Long: `Remove a previously installed extension by deleting its directory from the
bkt extensions folder. The name argument is the extension name (not the full
repository URL). Use "bkt extension list" to see installed extension names.`,
		Example: `  # Remove an extension by name
  bkt extension remove lint

  # Remove using the short alias
  bkt extension rm deploy`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runExtensionRemove(cmd, f, args[0])
		},
	}
	return cmd
}

func newExecCmd(f *cmdutil.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "exec <name> [args...]",
		Short: "Execute an installed extension",
		Long: `Run an installed extension by name, forwarding any additional arguments to the
extension executable. The extension runs in its own directory with
BKT_EXTENSION_DIR and BKT_EXTENSION_NAME environment variables set.
Sensitive bkt configuration variables (tokens, keyring passphrase) are
stripped from the environment before the extension process starts.`,
		Example: `  # Run an extension with no arguments
  bkt extension exec lint

  # Pass arguments to the extension
  bkt extension exec lint --fix --verbose

  # Run an extension that accepts a file path
  bkt extension exec formatter src/main.go`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runExtensionExec(cmd, f, args[0], args[1:])
		},
	}
	// Everything after the extension name belongs to the extension, flags
	// included.
	cmd.Flags().SetInterspersed(false)
	return cmd
}

func runExtensionInstall(cmd *cobra.Command, f *cmdutil.Factory, repo string) error {
	ios, err := f.Streams()
	if err != nil {
		return err
	}

	root, err := ensureExtensionRoot(f)
	if err != nil {
		return err
	}

	name := inferExtensionName(repo)
	if name == "" {
		return fmt.Errorf("unable to infer extension name from %q", repo)
	}
	if err := validateExtensionName(name); err != nil {
		return err
	}

	destination := filepath.Join(root, name)
	if _, err := os.Stat(destination); err == nil {
		return fmt.Errorf("extension %q is already installed", name)
	}

	args := []string{"clone", "--", repo, destination}
	gitCmd := exec.CommandContext(cmd.Context(), "git", args...)
	gitCmd.Stdout = ios.Out
	gitCmd.Stderr = ios.ErrOut
	gitCmd.Stdin = ios.In

	if err := gitCmd.Run(); err != nil {
		return fmt.Errorf("git clone failed: %w", err)
	}
	execPath, err := findExtensionExecutable(destination, name)
	if err != nil {
		if removeErr := os.RemoveAll(destination); removeErr != nil {
			return fmt.Errorf("%w; remove invalid extension: %v", err, removeErr)
		}
		return err
	}

	if _, err := fmt.Fprintf(ios.Out, "✓ Installed extension %s\n", name); err != nil {
		return err
	}
	if execPath != "" {
		rel, _ := filepath.Rel(root, execPath)
		if _, err := fmt.Fprintf(ios.Out, "  binary: %s\n", rel); err != nil {
			return err
		}
	}
	return nil
}

func runExtensionList(cmd *cobra.Command, f *cmdutil.Factory) error {
	ios, err := f.Streams()
	if err != nil {
		return err
	}

	root, err := extensionRoot(f)
	if err != nil {
		return err
	}

	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		entries = nil
	} else if err != nil {
		return err
	}

	type extensionSummary struct {
		Name       string `json:"name"`
		Path       string `json:"path"`
		Executable string `json:"executable,omitempty"`
	}

	var summaries []extensionSummary
	for _, entry := range entries {
		name := entry.Name()
		dir := filepath.Join(root, name)
		if !entry.IsDir() {
			info, err := os.Stat(dir)
			if err != nil || !info.IsDir() {
				continue
			}
		}
		execPath, _ := findExtensionExecutable(dir, name)
		rel := ""
		if execPath != "" {
			rel, _ = filepath.Rel(root, execPath)
		}
		summaries = append(summaries, extensionSummary{
			Name:       name,
			Path:       dir,
			Executable: rel,
		})
	}

	sort.Slice(summaries, func(i, j int) bool {
		return summaries[i].Name < summaries[j].Name
	})

	data := struct {
		Extensions []extensionSummary `json:"extensions"`
	}{Extensions: summaries}

	return cmdutil.WriteOutput(cmd, ios.Out, data, func() error {
		if len(summaries) == 0 {
			_, err := fmt.Fprintln(ios.Out, "No extensions installed. Use `bkt extension install <repository>` to add one.")
			return err
		}
		for _, ext := range summaries {
			line := ext.Name
			if ext.Executable != "" {
				line = fmt.Sprintf("%s\t%s", ext.Name, ext.Executable)
			}
			if _, err := fmt.Fprintln(ios.Out, line); err != nil {
				return err
			}
		}
		return nil
	})
}

func runExtensionRemove(cmd *cobra.Command, f *cmdutil.Factory, name string) error {
	if err := validateExtensionName(name); err != nil {
		return err
	}

	ios, err := f.Streams()
	if err != nil {
		return err
	}

	root, err := extensionRoot(f)
	if err != nil {
		return err
	}

	dir := filepath.Join(root, name)
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("extension %q is not installed", name)
	} else if err != nil {
		return err
	}

	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("remove extension: %w", err)
	}

	if _, err := fmt.Fprintf(ios.Out, "✓ Removed extension %s\n", name); err != nil {
		return err
	}
	return nil
}

func runExtensionExec(cmd *cobra.Command, f *cmdutil.Factory, name string, args []string) error {
	if err := validateExtensionName(name); err != nil {
		return err
	}

	ios, err := f.Streams()
	if err != nil {
		return err
	}

	root, err := extensionRoot(f)
	if err != nil {
		return err
	}

	dir := filepath.Join(root, name)
	if _, err := os.Stat(dir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("extension %q is not installed", name)
		}
		return err
	}

	execPath, err := findExtensionExecutable(dir, name)
	if err != nil {
		return err
	}

	cmdExec := exec.CommandContext(cmd.Context(), execPath, args...)
	cmdExec.Stdout = ios.Out
	cmdExec.Stderr = ios.ErrOut
	cmdExec.Stdin = ios.In
	cmdExec.Dir = dir
	cmdExec.Env = append(filterSensitiveEnv(os.Environ(), runtime.GOOS == "windows"),
		fmt.Sprintf("BKT_EXTENSION_DIR=%s", dir),
		fmt.Sprintf("BKT_EXTENSION_NAME=%s", name),
	)

	err = cmdExec.Run()
	var exitErr *exec.ExitError
	// Pass the extension's own exit code through without an extra message.
	// A negative code means a signal ended it; that stays an ordinary error.
	if errors.As(err, &exitErr) && exitErr.ExitCode() >= 0 {
		return &cmdutil.ExitError{Code: exitErr.ExitCode()}
	}
	return err
}

func extensionRoot(f *cmdutil.Factory) (string, error) {
	cfg, err := f.ResolveConfig()
	if err != nil {
		return "", err
	}
	path := cfg.Path()
	if strings.TrimSpace(path) == "" {
		return "", fmt.Errorf("configuration path unknown; run `bkt auth login` first")
	}
	return filepath.Join(filepath.Dir(path), "extensions"), nil
}

func ensureExtensionRoot(f *cmdutil.Factory) (string, error) {
	root, err := extensionRoot(f)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", err
	}
	return root, nil
}

func inferExtensionName(repo string) string {
	trimmed := strings.TrimSpace(repo)
	trimmed = strings.TrimSuffix(trimmed, ".git")
	trimmed = strings.TrimRight(trimmed, "/\\")

	// Treat backslashes as delimiters too so a local Windows path such as
	// C:\Users\me\bkt-demo infers the same final segment it would on a
	// forward-slash system. A name with separators is still rejected by
	// validateExtensionName once inferred.
	delim := strings.LastIndexAny(trimmed, "/:\\")
	if delim != -1 {
		trimmed = trimmed[delim+1:]
	}

	trimmed = strings.TrimPrefix(trimmed, "bkt-")
	return strings.TrimSpace(trimmed)
}

func findExtensionExecutable(dir, name string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}

	var candidates []string
	prefix := fmt.Sprintf("bkt-%s", name)
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		if entry.IsDir() {
			// consider bin/ subdirectory
			if entry.Name() == "bin" {
				subEntries, err := os.ReadDir(path)
				if err != nil {
					continue
				}
				for _, sub := range subEntries {
					executable := filepath.Join(path, sub.Name())
					if strings.HasPrefix(sub.Name(), prefix) && isExecutable(executable) {
						candidates = append(candidates, executable)
					}
				}
			}
			continue
		}
		if strings.HasPrefix(entry.Name(), prefix) && isExecutable(path) {
			candidates = append(candidates, path)
		}
	}

	if len(candidates) == 0 {
		return "", fmt.Errorf("no executable matching %q found in %s", prefix, dir)
	}

	sort.Strings(candidates)
	return candidates[0], nil
}

func isExecutable(path string) bool {
	// Stat follows links, so type and mode checks apply to the target file.
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	if runtime.GOOS == "windows" {
		ext := strings.ToLower(filepath.Ext(path))
		return ext == ".exe" || ext == ".bat" || ext == ".cmd" || ext == ".ps1"
	}
	return info.Mode().Perm()&0o111 != 0
}
