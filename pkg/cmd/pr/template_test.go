package pr

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/avivsinai/bitbucket-cli/pkg/iostreams"
)

func TestCreateTemplateSelection(t *testing.T) {
	dir := initCreateDefaultsGitRepo(t, "https://bitbucket.example.com/scm/PROJ/repo.git")
	t.Chdir(dir)
	if err := os.MkdirAll(".bitbucket/PULL_REQUEST_TEMPLATE", 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, ".bitbucket/pull_request_template.md", "## Summary\n")
	writeTestFile(t, ".bitbucket/PULL_REQUEST_TEMPLATE/fix.md", "## Regression\n")
	writeTestFile(t, ".bitbucket/PULL_REQUEST_TEMPLATE/ignored.txt", "ignored")
	writeTestFile(t, "pull_request_template.md", "fallback")
	runGitPRTest(t, dir, "add", ".")
	runGitPRTest(t, dir, "commit", "-m", "templates")
	writeTestFile(t, ".bitbucket/pull_request_template.md", "private draft")
	items, err := discoverPRTemplates(t.Context(), "")
	if err != nil || len(items) != 3 || items[0].path != ".bitbucket/pull_request_template.md" || items[2].path != ".bitbucket/PULL_REQUEST_TEMPLATE/fix.md" {
		t.Fatalf("templates = %+v, error = %v", items, err)
	}

	editor := writeTemplateEditor(t)
	edited := "Edited\n"
	if runtime.GOOS == "windows" {
		edited = "Edited\r\n"
	}
	for _, tc := range []struct {
		name                   string
		args                   []string
		want, wantOut, wantErr string
		terminal               bool
		input, ci              string
		clear, fail            bool
	}{
		{name: "no implicit body in scripts"},
		{name: "default file", args: []string{"--pr-template", "pull_request_template.md"}, want: "## Summary\n"},
		{name: "named file", args: []string{"-T", "fix.md", "--json"}, want: "## Regression\n"},
		{name: "other branch", args: []string{"-T", "fix.md", "--source", "main"}, wantErr: "not found"},
		{name: "unknown", args: []string{"-T", "unknown.md"}, wantErr: "not found"},
		{name: "empty", args: []string{"--pr-template="}, wantErr: "requires a file name"},
		{name: "body conflict", args: []string{"-T", "fix.md", "--body="}, wantErr: "cannot be used"},
		{name: "description conflict", args: []string{"-T", "fix.md", "--description", "text"}, wantErr: "cannot be used"},
		{name: "literal output", args: []string{"--template", "created"}, wantOut: "created"},
		{name: "literal output with body", args: []string{"--body", "text", "--template", "created"}, want: "text", wantOut: "created"},
		{name: "literal output with template", args: []string{"--pr-template", "fix.md", "--template", "created"}, want: "## Regression\n", wantOut: "created"},
		{name: "output expression", args: []string{"--body", "text", "--template", "pr:{{.ID}}"}, want: "text", wantOut: "pr:17"},
		{name: "both templates", args: []string{"-T", "fix.md", "--template", "pr:{{.ID}}"}, want: "## Regression\n", wantOut: "pr:17"},
		{name: "edit default", terminal: true, input: "\n", want: "## Summary\n" + edited},
		{name: "edit chosen template", terminal: true, input: "3\n", want: "## Regression\n" + edited},
		{name: "blank choice", terminal: true, input: "0\n"},
		{name: "explicit empty body bypasses picker", terminal: true, args: []string{"--body="}},
		{name: "no templates", terminal: true, args: []string{"--source", "main"}},
		{name: "invalid choice", terminal: true, input: "4\n", wantErr: "invalid template choice"},
		{name: "interrupted picker", terminal: true, wantErr: "choose template"},
		{name: "cleared edit cancels submission", terminal: true, args: []string{"-T", "fix.md"}, clear: true, wantErr: "empty description"},
		{name: "editor failure", terminal: true, fail: true, args: []string{"-T", "fix.md"}, wantErr: "edit description"},
		{name: "CI skips picker", terminal: true, ci: "true"},
		{name: "CI skips editor", terminal: true, ci: "true", args: []string{"-T", "fix.md"}, want: "## Regression\n"},
		{name: "JSON skips editor", terminal: true, args: []string{"--json", "-T", "fix.md"}, want: "## Regression\n"},
		{name: "output template skips picker", terminal: true, args: []string{"--template", "created"}, wantOut: "created"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CI", tc.ci)
			t.Setenv("VISUAL", "")
			t.Setenv("EDITOR", editor)
			t.Setenv("BKT_TEST_CLEAR", "")
			if tc.clear {
				t.Setenv("BKT_TEST_CLEAR", "1")
			}
			if tc.fail {
				t.Setenv("VISUAL", filepath.Join(t.TempDir(), "missing-editor"))
			}
			var got *string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost {
					http.NotFound(w, r)
					return
				}
				var body struct{ Description string }
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				got = &body.Description
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"id": 17, "title": "Fix"})
			}))
			defer server.Close()
			f := newForkCreateFactory(server.URL, "dc")
			if tc.terminal {
				f.IOStreams = iostreams.NewTerminal(io.NopCloser(strings.NewReader(tc.input)), f.IOStreams.Out, f.IOStreams.ErrOut)
			}
			root := &cobra.Command{Use: "bkt", SilenceErrors: true, SilenceUsage: true}
			root.PersistentFlags().Bool("json", false, "")
			root.PersistentFlags().String("template", "", "")
			root.AddCommand(newCreateCmd(f))
			root.SetArgs(append([]string{"create", "--title", "Fix", "--target", "main"}, tc.args...))
			err := root.Execute()
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) || got != nil {
					t.Fatalf("expected %q before POST, got %v, posted %v", tc.wantErr, err, got != nil)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got == nil {
				t.Fatal("missing POST")
			}
			if *got != tc.want {
				t.Fatalf("description = %q, want %q", *got, tc.want)
			}
			if out := f.IOStreams.Out.(*strings.Builder).String(); tc.wantOut != "" && out != tc.wantOut {
				t.Fatalf("output = %q, want %q", out, tc.wantOut)
			}
		})
	}
}

// Exercise the real editor subprocess and preserve the initial text so the
// request verifies which committed template the picker passed to the editor.
func writeTemplateEditor(t *testing.T) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "editor")
	script := "#!/bin/sh\nif [ \"$BKT_TEST_CLEAR\" = 1 ]; then : > \"$1\"; else echo Edited >> \"$1\"; fi\n"
	if runtime.GOOS == "windows" {
		file += ".cmd"
		script = "@echo off\r\nif defined BKT_TEST_CLEAR (type nul > \"%~1\") else (echo Edited>>\"%~1\")\r\n"
	}
	if err := os.WriteFile(file, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return file
}
