package pr

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/spf13/cobra"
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

	for _, tc := range []struct {
		name                   string
		args                   []string
		want, wantOut, wantErr string
	}{
		{"no implicit body in scripts", nil, "", "", ""},
		{"default file", []string{"--pr-template", "pull_request_template.md"}, "## Summary\n", "", ""},
		{"named file", []string{"-T", "fix.md", "--json"}, "## Regression\n", "", ""},
		{"other branch", []string{"-T", "fix.md", "--source", "main"}, "", "", "not found"},
		{"unknown", []string{"-T", "unknown.md"}, "", "", "not found"},
		{"empty", []string{"--pr-template="}, "", "", "requires a file name"},
		{"body conflict", []string{"-T", "fix.md", "--body="}, "", "", "cannot be used"},
		{"description conflict", []string{"-T", "fix.md", "--description", "text"}, "", "", "cannot be used"},
		{"literal output", []string{"--template", "created"}, "", "created", ""},
		{"literal output with body", []string{"--body", "text", "--template", "created"}, "text", "created", ""},
		{"literal output with template", []string{"--pr-template", "fix.md", "--template", "created"}, "## Regression\n", "created", ""},
		{"output expression", []string{"--body", "text", "--template", "pr:{{.ID}}"}, "text", "pr:17", ""},
		{"both templates", []string{"-T", "fix.md", "--template", "pr:{{.ID}}"}, "## Regression\n", "pr:17", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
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
