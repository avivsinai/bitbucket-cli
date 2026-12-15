package extension

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/avivsinai/bitbucket-cli/internal/config"
	"github.com/avivsinai/bitbucket-cli/pkg/cmdutil"
	"github.com/avivsinai/bitbucket-cli/pkg/iostreams"
)

func TestValidateExtensionName(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		wantErr string
	}{
		{name: "accepts simple name", input: "demo"},
		{name: "accepts dots", input: "demo.v2"},
		{name: "rejects slash", input: "demo/test", wantErr: `invalid extension name "demo/test": must not contain path separators or '..'`},
		{name: "rejects backslash", input: `demo\test`, wantErr: `invalid extension name "demo\\test": must not contain path separators or '..'`},
		{name: "rejects traversal", input: "../demo", wantErr: `invalid extension name "../demo": must not contain path separators or '..'`},
		// "." resolves to the extensions directory itself; `bkt extension
		// remove .` used to delete every installed extension.
		{name: "rejects current directory", input: ".", wantErr: `invalid extension name ".": must not be only dots or spaces`},
		{name: "rejects current directory with a trailing space", input: ". ", wantErr: `invalid extension name ". ": must not be only dots or spaces`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateExtensionName(tt.input)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("validateExtensionName returned error: %v", err)
				}
				return
			}

			if err == nil {
				t.Fatal("expected error")
			}
			if err.Error() != tt.wantErr {
				t.Fatalf("error = %q, want %q", err.Error(), tt.wantErr)
			}
		})
	}
}

func TestRunExtensionRemoveRejectsTraversalName(t *testing.T) {
	err := runExtensionRemove(&cobra.Command{}, nil, "../demo")
	if err == nil {
		t.Fatal("expected error")
	}
	if err.Error() != `invalid extension name "../demo": must not contain path separators or '..'` {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRunExtensionExecRejectsTraversalName(t *testing.T) {
	err := runExtensionExec(&cobra.Command{}, nil, "../demo", nil)
	if err == nil {
		t.Fatal("expected error")
	}
	if err.Error() != `invalid extension name "../demo": must not contain path separators or '..'` {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRunExtensionInstallUsesDoubleDash(t *testing.T) {
	f, _, _ := newExtensionTestFactory(t)
	helperDir := t.TempDir()
	argsFile := filepath.Join(helperDir, "git-args.txt")

	t.Setenv("EXTENSION_GIT_ARGS_FILE", argsFile)
	t.Setenv("PATH", helperDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	writeGitHelperScript(t, filepath.Join(helperDir, gitHelperName()))

	cmd := &cobra.Command{}
	cmd.SetContext(t.Context())

	if err := runExtensionInstall(cmd, f, "--upload-pack=evil"); err == nil {
		t.Fatal("runExtensionInstall returned nil error")
	}

	data, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", argsFile, err)
	}

	got := strings.Split(strings.TrimSpace(string(data)), "\n")
	want := []string{"clone", "--", "--upload-pack=evil", filepath.Join(extensionParentRootForTest(f), "--upload-pack=evil")}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("git args = %#v, want %#v", got, want)
	}
}

func TestRunExtensionExecFiltersSensitiveEnv(t *testing.T) {
	f, stdout, _ := newExtensionTestFactory(t)
	cfg, err := f.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig: %v", err)
	}

	t.Setenv("GO_WANT_EXTENSION_HELPER_PROCESS", "1")
	t.Setenv("BKT_TOKEN", "secret-token")
	t.Setenv("BKT_KEYRING_PASSPHRASE", "secret-passphrase")
	t.Setenv("BKT_ALLOW_INSECURE_STORE", "1")

	helperPath := filepath.Join(extensionRootForTest(cfg), helperExecutableName("demo"))
	if err := os.MkdirAll(filepath.Dir(helperPath), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	copyTestBinary(t, helperPath)

	cmd := &cobra.Command{}
	cmd.SetContext(t.Context())

	err = runExtensionExec(cmd, f, "demo", []string{"-test.run=TestExtensionHelperProcess"})
	if err != nil {
		t.Fatalf("runExtensionExec returned error: %v", err)
	}

	got := strings.TrimSpace(stdout.String())
	if got != "|||demo" {
		t.Fatalf("stdout = %q, want %q", got, "|||demo")
	}
}

// `bkt extension exec lint --fix`, the documented example, used to fail with
// "unknown flag: --fix" because bkt parsed the extension's flags as its own.
func TestExtensionExecForwardsFlagsAfterName(t *testing.T) {
	f, _, _ := newExtensionTestFactory(t)
	cmd := newExecCmd(f)
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	cmd.SetArgs([]string{"lint", "--fix", "--verbose"})

	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), `extension "lint" is not installed`) {
		t.Fatalf("error = %v, want the flags forwarded and the missing extension reported", err)
	}
}

// An extension exiting with code 3 made bkt print "Error: exit status 3" and exit 1.
func TestRunExtensionExecPassesThroughExitCode(t *testing.T) {
	f, _, _ := newExtensionTestFactory(t)
	cfg, err := f.ResolveConfig()
	if err != nil {
		t.Fatalf("ResolveConfig: %v", err)
	}

	t.Setenv("GO_WANT_EXTENSION_HELPER_PROCESS", "1")
	t.Setenv("EXTENSION_HELPER_EXIT3", "1")

	helperPath := filepath.Join(extensionRootForTest(cfg), helperExecutableName("demo"))
	if err := os.MkdirAll(filepath.Dir(helperPath), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	copyTestBinary(t, helperPath)

	cmd := &cobra.Command{}
	cmd.SetContext(t.Context())

	err = runExtensionExec(cmd, f, "demo", []string{"-test.run=TestExtensionHelperProcess"})
	var exitErr *cmdutil.ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != 3 || exitErr.Msg != "" {
		t.Fatalf("error = %#v, want silent ExitError code 3", err)
	}
}

func TestExtensionHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_EXTENSION_HELPER_PROCESS") != "1" {
		return
	}

	fmt.Printf("%s|%s|%s|%s",
		os.Getenv("BKT_TOKEN"),
		os.Getenv("BKT_KEYRING_PASSPHRASE"),
		os.Getenv("BKT_ALLOW_INSECURE_STORE"),
		os.Getenv("BKT_EXTENSION_NAME"),
	)
	if os.Getenv("EXTENSION_HELPER_EXIT3") == "1" {
		os.Exit(3)
	}
	os.Exit(0)
}

func TestExtensionRepositoryValidationAndSymlinkList(t *testing.T) {
	t.Run("install rejects and removes a repository without an executable", func(t *testing.T) {
		f, stdout, _ := newExtensionTestFactory(t)
		repo := filepath.Join(t.TempDir(), "empty")
		git := exec.Command("git", "init", repo)
		git.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "HOME="+t.TempDir())
		if output, err := git.CombinedOutput(); err != nil {
			t.Fatalf("git init: %v: %s", err, output)
		}
		cmd := NewCmdExtension(f)
		cmd.SilenceErrors, cmd.SilenceUsage = true, true
		cmd.SetArgs([]string{"install", repo})
		err := cmd.ExecuteContext(t.Context())
		if err == nil || !strings.Contains(err.Error(), `no executable matching "bkt-empty"`) {
			t.Fatalf("install error = %v, want missing executable", err)
		}
		if _, statErr := os.Stat(filepath.Join(extensionParentRootForTest(f), "empty")); !os.IsNotExist(statErr) {
			t.Errorf("extension install must remove the clone when no matching executable exists: stat error = %v", statErr)
		}
		if strings.Contains(stdout.String(), "Installed extension") {
			t.Errorf("failed install reported success: %q", stdout.String())
		}
	})

	t.Run("list includes symlinked extension directories", func(t *testing.T) {
		f, stdout, _ := newExtensionTestFactory(t)
		target := t.TempDir()
		if err := os.WriteFile(filepath.Join(target, helperExecutableName("demo")), []byte("fixture"), 0o755); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(extensionParentRootForTest(f), "demo")
		if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, link); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("directory symlinks unavailable: %v", err)
			}
			t.Fatal(err)
		}
		cmd := NewCmdExtension(f)
		cmd.SetArgs([]string{"list"})
		if err := cmd.ExecuteContext(t.Context()); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(stdout.String(), "demo\t"+filepath.Join("demo", helperExecutableName("demo"))) {
			t.Errorf("extension list must include a symlinked directory with a matching executable: %q", stdout.String())
		}
	})
}

func TestFindExtensionExecutableFollowsFileSymlinks(t *testing.T) {
	for _, subdir := range []string{".", "bin"} {
		t.Run(subdir, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, subdir)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}

			target := filepath.Join(t.TempDir(), helperExecutableName("target"))
			if err := os.WriteFile(target, []byte("fixture"), 0o755); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(dir, helperExecutableName("demo"))
			if err := os.Symlink(target, link); err != nil {
				if runtime.GOOS == "windows" {
					t.Skipf("file symlinks unavailable: %v", err)
				}
				t.Fatal(err)
			}

			got, err := findExtensionExecutable(root, "demo")
			if err != nil || got != link {
				t.Fatalf("findExtensionExecutable = %q, %v; want %q", got, err, link)
			}
		})
	}
}

func TestIsExecutableRejectsNonFiles(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, helperExecutableName("directory"))
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{dir, filepath.Join(root, helperExecutableName("missing"))} {
		if isExecutable(path) {
			t.Errorf("isExecutable(%q) = true for a path without a regular file", path)
		}
	}
}

func newExtensionTestFactory(t *testing.T) (*cmdutil.Factory, *strings.Builder, *strings.Builder) {
	t.Helper()

	cfgDir := t.TempDir()
	t.Setenv("BKT_CONFIG_DIR", cfgDir)

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}

	var stdout, stderr strings.Builder
	f := &cmdutil.Factory{
		ExecutableName: "bkt",
		IOStreams: &iostreams.IOStreams{
			Out:    &stdout,
			ErrOut: &stderr,
			In:     io.NopCloser(strings.NewReader("")),
		},
		Config: func() (*config.Config, error) {
			return cfg, nil
		},
	}

	return f, &stdout, &stderr
}

func extensionRootForTest(cfg *config.Config) string {
	return filepath.Join(filepath.Dir(cfg.Path()), "extensions", "demo")
}

func extensionParentRootForTest(f *cmdutil.Factory) string {
	cfg, err := f.ResolveConfig()
	if err != nil {
		panic(err)
	}
	return filepath.Join(filepath.Dir(cfg.Path()), "extensions")
}

func helperExecutableName(name string) string {
	if runtime.GOOS == "windows" {
		return "bkt-" + name + ".exe"
	}
	return "bkt-" + name
}

func copyTestBinary(t *testing.T, target string) {
	t.Helper()

	src, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", src, err)
	}

	mode := os.FileMode(0o755)
	if runtime.GOOS == "windows" {
		mode = 0o644
	}
	if err := os.WriteFile(target, data, mode); err != nil {
		t.Fatalf("WriteFile(%s): %v", target, err)
	}
}

func writeGitHelperScript(t *testing.T, target string) {
	t.Helper()

	if runtime.GOOS == "windows" {
		exe, err := os.Executable()
		if err != nil {
			t.Fatalf("os.Executable: %v", err)
		}
		exe = strings.ReplaceAll(exe, "%", "%%")
		script := "@echo off\r\n" +
			"set GO_WANT_EXTENSION_GIT_HELPER_PROCESS=1\r\n" +
			"\"" + exe + "\" -test.run=TestExtensionGitHelperProcess -- %*\r\n" +
			"exit /b %ERRORLEVEL%\r\n"
		if err := os.WriteFile(target, []byte(script), 0o644); err != nil {
			t.Fatalf("WriteFile(%s): %v", target, err)
		}
		return
	}

	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$EXTENSION_GIT_ARGS_FILE\"\n"
	if err := os.WriteFile(target, []byte(script), 0o755); err != nil {
		t.Fatalf("WriteFile(%s): %v", target, err)
	}
}

func gitHelperName() string {
	if runtime.GOOS == "windows" {
		return "git.bat"
	}
	return "git"
}

func TestExtensionGitHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_EXTENSION_GIT_HELPER_PROCESS") != "1" {
		return
	}

	args := extensionTestArgsAfterDoubleDash(os.Args)
	if err := os.WriteFile(os.Getenv("EXTENSION_GIT_ARGS_FILE"), []byte(strings.Join(args, "\n")), 0o644); err != nil {
		panic(err)
	}
	os.Exit(0)
}

func extensionTestArgsAfterDoubleDash(args []string) []string {
	for i, arg := range args {
		if arg == "--" {
			return args[i+1:]
		}
	}
	return nil
}

func TestFilterSensitiveEnvDropsCredentials(t *testing.T) {
	passthrough := []string{
		"BKT_HOST=https://fixture.invalid",
		"BKT_EXTRA_HEADERS_HINT=fixture",
		"NOTE=BKT_EXTRA_HEADERS=fixture",
		"=C:=C:\\fixture",
	}
	mixedCase := []string{
		"bkt_token=fixture",
		"bKt_ExTrA_hEaDeRs=fixture",
		"bkt_keyring_passphrase=fixture",
		"bkt_allow_insecure_store=1",
	}
	entries := append([]string{"BKT_TOKEN=fixture", "BKT_EXTRA_HEADERS=fixture"}, mixedCase...)
	entries = append(entries, passthrough...)

	tests := []struct {
		name       string
		ignoreCase bool
		want       []string
	}{
		{name: "windows", ignoreCase: true, want: passthrough},
		{name: "case-sensitive", want: append(slices.Clone(mixedCase), passthrough...)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := filterSensitiveEnv(entries, tt.ignoreCase); !slices.Equal(got, tt.want) {
				t.Errorf("filtered environment = %q, want %q", got, tt.want)
			}
		})
	}
}
