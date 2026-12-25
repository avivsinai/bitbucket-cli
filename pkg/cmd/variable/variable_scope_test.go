package variable_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/avivsinai/bitbucket-cli/internal/config"
	"github.com/avivsinai/bitbucket-cli/pkg/cmd/root"
	"github.com/avivsinai/bitbucket-cli/pkg/cmdutil"
	"github.com/avivsinai/bitbucket-cli/pkg/iostreams"
)

// variableServer keeps variables under one collection path and answers 404
// for every other variable path, so a command that picks the wrong scope fails.
func variableServer(t *testing.T, collection string) *httptest.Server {
	t.Helper()
	type variable struct {
		UUID    string `json:"uuid"`
		Key     string `json:"key"`
		Value   string `json:"value"`
		Secured bool   `json:"secured"`
	}
	var stored []variable
	created := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/repositories/team/app/environments" {
			_, _ = io.WriteString(w, `{"values":[{"uuid":"{00000000-0000-4000-8000-0000000000e1}","name":"Production","slug":"production"}]}`)
			return
		}
		path := strings.TrimSuffix(r.URL.Path, "/")
		var body variable
		if r.Method == http.MethodPost || r.Method == http.MethodPut {
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if path == collection {
			switch r.Method {
			case http.MethodGet:
				_ = json.NewEncoder(w).Encode(map[string]any{"values": stored})
			case http.MethodPost:
				created++
				body.UUID = fmt.Sprintf("{00000000-0000-4000-8000-%012d}", created)
				stored = append(stored, body)
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(body)
			}
			return
		}
		for i := range stored {
			if path != collection+"/"+stored[i].UUID {
				continue
			}
			switch r.Method {
			case http.MethodPut:
				body.UUID = stored[i].UUID
				stored[i] = body
				_ = json.NewEncoder(w).Encode(body)
			case http.MethodDelete:
				stored = append(stored[:i], stored[i+1:]...)
				w.WriteHeader(http.StatusNoContent)
			}
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func runVariable(t *testing.T, host *config.Host, ctxCfg *config.Context, args ...string) (string, error) {
	t.Helper()
	t.Setenv("BKT_NO_UPDATE_CHECK", "1")
	ctxCfg.Host = "test"
	stdout := &bytes.Buffer{}
	cfg := &config.Config{
		ActiveContext: "test",
		Contexts:      map[string]*config.Context{"test": ctxCfg},
		Hosts:         map[string]*config.Host{"test": host},
	}
	cmd, err := root.NewCmdRoot(&cmdutil.Factory{
		ExecutableName: "bkt",
		IOStreams: &iostreams.IOStreams{
			In: io.NopCloser(bytes.NewReader(nil)), Out: stdout, ErrOut: io.Discard,
		},
		Config: func() (*config.Config, error) { return cfg, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	cmd.SetArgs(append([]string{"variable"}, args...))
	err = cmd.ExecuteContext(context.Background())
	return stdout.String(), err
}

func TestVariableCommandsUseTheSelectedScope(t *testing.T) {
	envFile := filepath.Join(t.TempDir(), "vars.env")
	if err := os.WriteFile(envFile, []byte("REGION=eu\nZONE=b\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct {
		name       string
		flags      []string
		collection string
		location   string
	}{
		{"repository", nil, "/repositories/team/app/pipelines_config/variables", "team/app"},
		{"workspace", []string{"--scope", "workspace"}, "/workspaces/team/pipelines-config/variables", "team"},
		{"deployment", []string{"--deployment", "production"}, "/repositories/team/app/deployments_config/environments/{00000000-0000-4000-8000-0000000000e1}/variables", "team/app (deployment: production)"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			host := &config.Host{Kind: "cloud", BaseURL: variableServer(t, tt.collection).URL, Token: "synthetic-" + "credential"}
			for _, step := range []struct {
				args []string
				want string
			}{
				{[]string{"list"}, "No " + tt.name + " variables found in " + tt.location + ".\n"},
				{[]string{"set", "REGION", "--body", "us"}, "Created variable \"REGION\" in " + tt.location + ".\n"},
				{[]string{"set", "REGION", "--body", "il"}, "Updated variable \"REGION\" in " + tt.location + ".\n"},
				{[]string{"get", "REGION"}, "REGION=il\n"},
				{[]string{"set", "--env-file", envFile}, "Created 1 and updated 1 variables in " + tt.location + ".\n"},
				{[]string{"list"}, "REGION\teu\t(secured=false)\nZONE\tb\t(secured=false)\n"},
				{[]string{"delete", "REGION", "--yes"}, "Deleted variable \"REGION\" from " + tt.location + ".\n"},
				{[]string{"list"}, "ZONE\tb\t(secured=false)\n"},
			} {
				got, err := runVariable(t, host, &config.Context{Workspace: "team", DefaultRepo: "app"}, append(step.args, tt.flags...)...)
				if err != nil {
					t.Fatalf("%v: %v", step.args, err)
				}
				if got != step.want {
					t.Fatalf("%v printed %q, want %q", step.args, got, step.want)
				}
			}
			for _, command := range []string{"get", "delete"} {
				_, err := runVariable(t, host, &config.Context{Workspace: "team", DefaultRepo: "app"}, append([]string{command, "REGION"}, tt.flags...)...)
				if want := `variable "REGION" not found in ` + tt.location; err == nil || err.Error() != want {
					t.Fatalf("%s of a deleted variable: err = %v, want %s", command, err, want)
				}
			}
		})
	}
}

func TestVariableScopeRefusals(t *testing.T) {
	cloud := &config.Host{Kind: "cloud", BaseURL: variableServer(t, "/none").URL, Token: "synthetic-" + "credential"}
	for _, tt := range []struct {
		name string
		host *config.Host
		ctx  config.Context
		args []string
		want string
	}{
		{"data center", &config.Host{Kind: "dc", BaseURL: cloud.BaseURL, Token: cloud.Token}, config.Context{}, nil, "only available for Bitbucket Cloud"},
		{"unknown scope", cloud, config.Context{Workspace: "team"}, []string{"--scope", "project"}, `invalid scope "project"`},
		{"no workspace", cloud, config.Context{}, nil, "workspace required"},
		{"no repository", cloud, config.Context{Workspace: "team"}, nil, "repository slug required"},
		{"no environment name", cloud, config.Context{Workspace: "team", DefaultRepo: "app"}, []string{"--scope", "deployment"}, "deployment environment name is required"},
		{"unknown environment", cloud, config.Context{Workspace: "team", DefaultRepo: "app"}, []string{"--deployment", "staging"}, "available: Production"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := runVariable(t, tt.host, &tt.ctx, append([]string{"list"}, tt.args...)...)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
		})
	}
}
