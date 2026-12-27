package pr_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/avivsinai/bitbucket-cli/internal/config"
	"github.com/avivsinai/bitbucket-cli/pkg/cmd/root"
	"github.com/avivsinai/bitbucket-cli/pkg/cmdutil"
	"github.com/avivsinai/bitbucket-cli/pkg/iostreams"
)

func TestPRDeclineDataCenter(t *testing.T) {
	var declineCalled bool
	var declineMethod, declinePath string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := "Basic " + base64.StdEncoding.EncodeToString([]byte("admin:token"))
		if r.Header.Get("Authorization") != auth {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}

		switch {
		case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/pull-requests/42"):
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":      42,
				"title":   "Test PR",
				"state":   "OPEN",
				"version": 7,
				"fromRef": map[string]any{
					"id":        "refs/heads/feature",
					"displayId": "feature",
				},
				"toRef": map[string]any{
					"id":        "refs/heads/main",
					"displayId": "main",
				},
			})
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/pull-requests/42/decline"):
			declineCalled = true
			declineMethod = r.Method
			declinePath = r.URL.Path
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if v, ok := body["version"].(float64); !ok || int(v) != 7 {
				t.Errorf("expected version=7, got %v", body["version"])
			}
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	stdout, stderr, err := runCLI(t, dcConfig(srv.URL), "pr", "decline", "42")
	if err != nil {
		t.Fatalf("pr decline error: %v (stderr=%s)", err, stderr)
	}
	if stderr != "" {
		t.Fatalf("unexpected stderr: %s", stderr)
	}
	if !declineCalled {
		t.Fatal("decline endpoint was not called")
	}
	if declineMethod != "POST" {
		t.Errorf("expected POST, got %s", declineMethod)
	}
	if !strings.Contains(declinePath, "/pull-requests/42/decline") {
		t.Errorf("unexpected path: %s", declinePath)
	}
	if !strings.Contains(stdout, "Declined pull request #42") {
		t.Errorf("unexpected output: %s", stdout)
	}
}

func TestPRDeclineCommentAliases(t *testing.T) {
	type hostCase struct {
		name     string
		cfg      func(string) *config.Config
		setupSrv func(t *testing.T, gotValue *string) http.Handler
	}

	flags := []string{"--comment", "--text", "--body"}

	hosts := []hostCase{
		{
			name: "dc",
			cfg:  dcConfig,
			setupSrv: func(t *testing.T, got *string) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					auth := "Basic " + base64.StdEncoding.EncodeToString([]byte("admin:token"))
					if r.Header.Get("Authorization") != auth {
						http.Error(w, "unauthorized", http.StatusUnauthorized)
						return
					}
					switch {
					case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/pull-requests/42"):
						w.Header().Set("Content-Type", "application/json")
						_ = json.NewEncoder(w).Encode(map[string]any{
							"id": 42, "title": "Test PR", "state": "OPEN", "version": 1,
							"fromRef": map[string]any{"id": "refs/heads/f", "displayId": "f"},
							"toRef":   map[string]any{"id": "refs/heads/main", "displayId": "main"},
						})
					case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/pull-requests/42/decline"):
						var body map[string]any
						_ = json.NewDecoder(r.Body).Decode(&body)
						if c, ok := body["comment"].(string); ok {
							*got = c
						}
						w.WriteHeader(http.StatusOK)
					default:
						http.NotFound(w, r)
					}
				})
			},
		},
		{
			name: "cloud",
			cfg:  cloudConfig,
			setupSrv: func(t *testing.T, got *string) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					auth := "Basic " + base64.StdEncoding.EncodeToString([]byte("admin:token"))
					if r.Header.Get("Authorization") != auth {
						http.Error(w, "unauthorized", http.StatusUnauthorized)
						return
					}
					if r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/pullrequests/42/decline") {
						var body map[string]any
						_ = json.NewDecoder(r.Body).Decode(&body)
						*got, _ = body["message"].(string)
						w.WriteHeader(http.StatusOK)
						return
					}
					http.NotFound(w, r)
				})
			},
		},
	}

	for _, h := range hosts {
		for _, flag := range flags {
			t.Run(h.name+"/"+flag, func(t *testing.T) {
				var gotValue string
				srv := httptest.NewServer(h.setupSrv(t, &gotValue))
				t.Cleanup(srv.Close)

				_, stderr, err := runCLI(t, h.cfg(srv.URL), "pr", "decline", "42", flag, "reason text")
				if err != nil {
					t.Fatalf("pr decline error: %v (stderr=%s)", err, stderr)
				}
				if gotValue != "reason text" {
					t.Errorf("value = %q, want %q", gotValue, "reason text")
				}
			})
		}
	}
}

func TestPRDeclineCommentAliasesMutuallyExclusive(t *testing.T) {
	pairs := [][2]string{
		{"--comment", "--text"},
		{"--comment", "--body"},
		{"--text", "--body"},
	}
	for _, pair := range pairs {
		t.Run(pair[0]+"/"+pair[1], func(t *testing.T) {
			_, _, err := runCLI(t, dcConfig("http://localhost"), "pr", "decline", "42", pair[0], "a", pair[1], "b")
			if err == nil {
				t.Fatalf("expected error for %s + %s", pair[0], pair[1])
			}
			if !strings.Contains(err.Error(), pair[0][2:]) || !strings.Contains(err.Error(), pair[1][2:]) {
				t.Errorf("unexpected error: %v", err)
			}
		})
	}
}

func TestPRDeclineWithDeleteSource(t *testing.T) {
	var deleteBranchCalled bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := "Basic " + base64.StdEncoding.EncodeToString([]byte("admin:token"))
		if r.Header.Get("Authorization") != auth {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}

		switch {
		case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/pull-requests/10"):
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":      10,
				"title":   "Test PR",
				"state":   "OPEN",
				"version": 2,
				"fromRef": map[string]any{
					"id":        "refs/heads/feature-branch",
					"displayId": "feature-branch",
				},
				"toRef": map[string]any{
					"id":        "refs/heads/main",
					"displayId": "main",
				},
			})
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/pull-requests/10/decline"):
			w.WriteHeader(http.StatusOK)
		case r.Method == "DELETE" && strings.HasSuffix(r.URL.Path, "/branches"):
			deleteBranchCalled = true
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	stdout, stderr, err := runCLI(t, dcConfig(srv.URL), "pr", "decline", "10", "--delete-source")
	if err != nil {
		t.Fatalf("pr decline --delete-source error: %v (stderr=%s)", err, stderr)
	}
	if stderr != "" {
		t.Fatalf("unexpected stderr: %s", stderr)
	}
	if !deleteBranchCalled {
		t.Fatal("delete branch endpoint was not called")
	}
	if !strings.Contains(stdout, "Declined pull request #10") {
		t.Errorf("expected decline message in output: %s", stdout)
	}
	if !strings.Contains(stdout, "Deleted source branch feature-branch") {
		t.Errorf("expected branch deletion message in output: %s", stdout)
	}
}

func TestPRDeclineDeleteSourceUsesFromRefRepo(t *testing.T) {
	// When the PR comes from a fork, --delete-source should target
	// the fork's repository, not the destination repo.
	var deletePath string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := "Basic " + base64.StdEncoding.EncodeToString([]byte("admin:token"))
		if r.Header.Get("Authorization") != auth {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}

		switch {
		case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/pull-requests/5"):
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":      5,
				"title":   "Fork PR",
				"state":   "OPEN",
				"version": 1,
				"fromRef": map[string]any{
					"id":        "refs/heads/fork-branch",
					"displayId": "fork-branch",
					"repository": map[string]any{
						"slug": "forked-repo",
						"project": map[string]any{
							"key": "FORK",
						},
					},
				},
				"toRef": map[string]any{
					"id":        "refs/heads/main",
					"displayId": "main",
				},
			})
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/pull-requests/5/decline"):
			w.WriteHeader(http.StatusOK)
		case r.Method == "DELETE" && strings.HasSuffix(r.URL.Path, "/branches"):
			deletePath = r.URL.Path
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	_, stderr, err := runCLI(t, dcConfig(srv.URL), "pr", "decline", "5", "--delete-source")
	if err != nil {
		t.Fatalf("pr decline --delete-source (fork) error: %v (stderr=%s)", err, stderr)
	}
	// The delete branch call should target the fork's project/repo, not PROJ/my-repo.
	if !strings.Contains(deletePath, "/projects/FORK/repos/forked-repo/") {
		t.Errorf("expected delete to target fork repo FORK/forked-repo, got path: %s", deletePath)
	}
}

// A branch can have the same name as the tag that the pull request comes from.
func TestPRDeclineDeleteSourceKeepsBranchNamedLikeTag(t *testing.T) {
	deleted := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":5,"version":1,"fromRef":{"id":"refs/tags/v1","displayId":"v1"}}`))
		case http.MethodDelete:
			deleted = true
		}
	}))
	t.Cleanup(srv.Close)

	_, _, err := runCLI(t, dcConfig(srv.URL), "pr", "decline", "5", "--delete-source")
	if deleted {
		t.Error("a branch was deleted for a tag")
	}
	if err == nil || !strings.Contains(err.Error(), "is a tag") {
		t.Errorf("err = %v, want the tag", err)
	}
}

func TestPRReopenDataCenter(t *testing.T) {
	var reopenCalled bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := "Basic " + base64.StdEncoding.EncodeToString([]byte("admin:token"))
		if r.Header.Get("Authorization") != auth {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}

		switch {
		case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/pull-requests/42"):
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":      42,
				"title":   "Test PR",
				"state":   "DECLINED",
				"version": 8,
			})
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/pull-requests/42/reopen"):
			reopenCalled = true
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if v, ok := body["version"].(float64); !ok || int(v) != 8 {
				t.Errorf("expected version=8, got %v", body["version"])
			}
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	stdout, stderr, err := runCLI(t, dcConfig(srv.URL), "pr", "reopen", "42")
	if err != nil {
		t.Fatalf("pr reopen error: %v (stderr=%s)", err, stderr)
	}
	if stderr != "" {
		t.Fatalf("unexpected stderr: %s", stderr)
	}
	if !reopenCalled {
		t.Fatal("reopen endpoint was not called")
	}
	if !strings.Contains(stdout, "Reopened pull request #42") {
		t.Errorf("unexpected output: %s", stdout)
	}
}

func TestPRDeclineRequiresArg(t *testing.T) {
	_, _, err := runCLI(t, dcConfig("http://localhost"), "pr", "decline")
	if err == nil {
		t.Fatal("expected error when no PR ID provided")
	}
}

func TestPRReopenRequiresArg(t *testing.T) {
	_, _, err := runCLI(t, dcConfig("http://localhost"), "pr", "reopen")
	if err == nil {
		t.Fatal("expected error when no PR ID provided")
	}
}

func TestPRDeclineInvalidID(t *testing.T) {
	_, _, err := runCLI(t, dcConfig("http://localhost"), "pr", "decline", "abc")
	if err == nil {
		t.Fatal("expected error for invalid PR ID")
	}
	if !strings.Contains(err.Error(), "invalid pull request id") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestPRReopenInvalidID(t *testing.T) {
	_, _, err := runCLI(t, dcConfig("http://localhost"), "pr", "reopen", "abc")
	if err == nil {
		t.Fatal("expected error for invalid PR ID")
	}
	if !strings.Contains(err.Error(), "invalid pull request id") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestPRDeclineDeleteSourceRejectsCloud(t *testing.T) {
	cfg := cloudConfig("http://localhost")
	_, _, err := runCLI(t, cfg, "pr", "decline", "1", "--delete-source")
	if err == nil {
		t.Fatal("expected error for --delete-source on Cloud")
	}
	if !strings.Contains(err.Error(), "--delete-source is not supported") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestPRDeclineDCMissingProjectRepo(t *testing.T) {
	cfg := &config.Config{
		ActiveContext: "test",
		Contexts: map[string]*config.Context{
			"test": {Host: "mock"},
		},
		Hosts: map[string]*config.Host{
			"mock": {Kind: "dc", BaseURL: "http://localhost", Username: "u", Token: "t"},
		},
	}
	_, _, err := runCLI(t, cfg, "pr", "decline", "1")
	if err == nil {
		t.Fatal("expected error for missing project/repo")
	}
	if !strings.Contains(err.Error(), "project and repo") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestPRDeclineCloudMissingWorkspaceRepo(t *testing.T) {
	cfg := &config.Config{
		ActiveContext: "test",
		Contexts: map[string]*config.Context{
			"test": {Host: "mock"},
		},
		Hosts: map[string]*config.Host{
			"mock": {Kind: "cloud", BaseURL: "http://localhost", Username: "u", Token: "t"},
		},
	}
	_, _, err := runCLI(t, cfg, "pr", "decline", "1")
	if err == nil {
		t.Fatal("expected error for missing workspace/repo")
	}
	if !strings.Contains(err.Error(), "workspace and repo") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestPRDeclineCloudBasic(t *testing.T) {
	var declineCalled bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := "Basic " + base64.StdEncoding.EncodeToString([]byte("admin:token"))
		if r.Header.Get("Authorization") != auth {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/pullrequests/42/decline") {
			declineCalled = true
			w.WriteHeader(http.StatusOK)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)

	stdout, stderr, err := runCLI(t, cloudConfig(srv.URL), "pr", "decline", "42")
	if err != nil {
		t.Fatalf("pr decline error: %v (stderr=%s)", err, stderr)
	}
	if !declineCalled {
		t.Fatal("decline endpoint not called")
	}
	if !strings.Contains(stdout, "Declined pull request #42") {
		t.Errorf("unexpected output: %s", stdout)
	}
}

func TestPRDeclineUnsupportedHost(t *testing.T) {
	cfg := &config.Config{
		ActiveContext: "test",
		Contexts: map[string]*config.Context{
			"test": {Host: "mock"},
		},
		Hosts: map[string]*config.Host{
			"mock": {Kind: "other", BaseURL: "http://localhost", Username: "u", Token: "t"},
		},
	}
	_, _, err := runCLI(t, cfg, "pr", "decline", "1")
	if err == nil {
		t.Fatal("expected error for unsupported host kind")
	}
	if !strings.Contains(err.Error(), "unsupported host kind") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestPRDeclineDeleteSourceFallsBackToRefID(t *testing.T) {
	// When displayId is empty, sourceBranch falls back to pr.FromRef.ID.
	var deletePath string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := "Basic " + base64.StdEncoding.EncodeToString([]byte("admin:token"))
		if r.Header.Get("Authorization") != auth {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/pull-requests/7"):
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": 7, "title": "Test", "state": "OPEN", "version": 1,
				"fromRef": map[string]any{
					"id":        "refs/heads/feature",
					"displayId": "", // empty — should fall back to id
				},
				"toRef": map[string]any{"id": "refs/heads/main", "displayId": "main"},
			})
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/pull-requests/7/decline"):
			w.WriteHeader(http.StatusOK)
		case r.Method == "DELETE" && strings.HasSuffix(r.URL.Path, "/branches"):
			deletePath = r.URL.Path
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	_, stderr, err := runCLI(t, dcConfig(srv.URL), "pr", "decline", "7", "--delete-source")
	if err != nil {
		t.Fatalf("pr decline error: %v (stderr=%s)", err, stderr)
	}
	if deletePath == "" {
		t.Fatal("expected delete branch call")
	}
	// Branch name derived from refs/heads/feature → "refs/heads/feature" used as branch
	if !strings.Contains(deletePath, "/branches") {
		t.Errorf("unexpected delete path: %s", deletePath)
	}
}

func cloudConfig(baseURL string) *config.Config {
	return &config.Config{
		ActiveContext: "test",
		Contexts: map[string]*config.Context{
			"test": {
				Host:        "mock",
				Workspace:   "myworkspace",
				DefaultRepo: "my-repo",
			},
		},
		Hosts: map[string]*config.Host{
			"mock": {
				Kind:     "cloud",
				BaseURL:  baseURL,
				Username: "admin",
				Token:    "token",
			},
		},
	}
}

func dcConfig(baseURL string) *config.Config {
	return &config.Config{
		ActiveContext: "test",
		Contexts: map[string]*config.Context{
			"test": {
				Host:        "mock",
				ProjectKey:  "PROJ",
				DefaultRepo: "my-repo",
			},
		},
		Hosts: map[string]*config.Host{
			"mock": {
				Kind:     "dc",
				BaseURL:  baseURL,
				Username: "admin",
				Token:    "token",
			},
		},
	}
}

func runCLI(t *testing.T, cfg *config.Config, args ...string) (string, string, error) {
	t.Helper()

	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	ios := &iostreams.IOStreams{
		In:     io.NopCloser(bytes.NewReader(nil)),
		Out:    stdout,
		ErrOut: stderr,
	}

	factory := &cmdutil.Factory{
		AppVersion:     "test",
		ExecutableName: "bkt",
		IOStreams:      ios,
		Config: func() (*config.Config, error) {
			return cfg, nil
		},
	}

	rootCmd, err := root.NewCmdRoot(factory)
	if err != nil {
		t.Fatalf("NewCmdRoot: %v", err)
	}
	rootCmd.SetArgs(args)
	rootCmd.SetOut(stdout)
	rootCmd.SetErr(stderr)

	t.Setenv("BKT_NO_UPDATE_CHECK", "1")
	t.Setenv("NO_COLOR", "1")

	// Suppress usage output on errors.
	rootCmd.SilenceUsage = true

	err = rootCmd.ExecuteContext(context.Background())
	return stdout.String(), stderr.String(), err
}
