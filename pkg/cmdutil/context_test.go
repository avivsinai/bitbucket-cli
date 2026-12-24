package cmdutil

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/avivsinai/bitbucket-cli/internal/config"
	"github.com/avivsinai/bitbucket-cli/internal/remote"
	"github.com/avivsinai/bitbucket-cli/internal/secret"
)

func newTestFactory(cfg *config.Config) *Factory {
	return &Factory{
		ExecutableName: "bkt",
		Config: func() (*config.Config, error) {
			return cfg, nil
		},
	}
}

func TestResolveHostWithHostKey(t *testing.T) {
	cfg := &config.Config{
		Hosts: map[string]*config.Host{
			"bitbucket.example.com": {
				Kind:    "dc",
				BaseURL: "https://bitbucket.example.com",
				Token:   "test-token",
			},
		},
	}
	f := newTestFactory(cfg)

	key, host, err := ResolveHost(f, "", "bitbucket.example.com")
	if err != nil {
		t.Fatalf("ResolveHost returned error: %v", err)
	}
	if key != "bitbucket.example.com" {
		t.Fatalf("key = %q, want bitbucket.example.com", key)
	}
	if host == nil || host.BaseURL != "https://bitbucket.example.com" {
		t.Fatalf("unexpected host: %#v", host)
	}
}

func TestLoadHostTokenBypassesKeyringWhenEnvTokenSet(t *testing.T) {
	host := &config.Host{
		Kind:               "dc",
		BaseURL:            "https://bitbucket.example.com",
		AllowInsecureStore: true,
	}

	t.Setenv(secret.EnvToken, "env-token")

	// Make keyring usage fail in headless file-backend mode.
	t.Setenv("KEYRING_BACKEND", "file")
	t.Setenv("SSH_CONNECTION", "1")
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
	t.Setenv("BKT_KEYRING_PASSPHRASE", "")
	t.Setenv("KEYRING_FILE_PASSWORD", "")
	t.Setenv("KEYRING_PASSWORD", "")

	if err := loadHostToken("bkt", "bitbucket.example.com", host); err != nil {
		t.Fatalf("loadHostToken returned error: %v", err)
	}
	if host.Token != "env-token" {
		t.Fatalf("token = %q, want %q", host.Token, "env-token")
	}
}

func TestLoadHostTokenEnvTokenTakesPrecedence(t *testing.T) {
	host := &config.Host{
		Kind:    "dc",
		BaseURL: "https://bitbucket.example.com",
		Token:   "stored-token",
	}

	t.Setenv(secret.EnvToken, "env-token")

	if err := loadHostToken("bkt", "bitbucket.example.com", host); err != nil {
		t.Fatalf("loadHostToken returned error: %v", err)
	}
	if host.Token != "env-token" {
		t.Fatalf("token = %q, want %q", host.Token, "env-token")
	}
}

func TestResolveHostWithHostURL(t *testing.T) {
	cfg := &config.Config{
		Hosts: map[string]*config.Host{
			"bitbucket.example.com": {
				Kind:    "dc",
				BaseURL: "https://bitbucket.example.com",
				Token:   "test-token",
			},
		},
	}
	f := newTestFactory(cfg)

	key, host, err := ResolveHost(f, "", "https://bitbucket.example.com")
	if err != nil {
		t.Fatalf("ResolveHost returned error: %v", err)
	}
	if key != "bitbucket.example.com" {
		t.Fatalf("key = %q, want bitbucket.example.com", key)
	}
	if host == nil || host.BaseURL != "https://bitbucket.example.com" {
		t.Fatalf("unexpected host: %#v", host)
	}
}

func TestResolveHostWithContext(t *testing.T) {
	cfg := &config.Config{
		ActiveContext: "dev",
		Contexts: map[string]*config.Context{
			"dev": {
				Host: "bitbucket.example.com",
			},
		},
		Hosts: map[string]*config.Host{
			"bitbucket.example.com": {
				Kind:    "dc",
				BaseURL: "https://bitbucket.example.com",
				Token:   "test-token",
			},
		},
	}
	f := newTestFactory(cfg)

	key, host, err := ResolveHost(f, "", "")
	if err != nil {
		t.Fatalf("ResolveHost returned error: %v", err)
	}
	if key != "bitbucket.example.com" {
		t.Fatalf("key = %q, want bitbucket.example.com", key)
	}
	if host == nil || host.BaseURL != "https://bitbucket.example.com" {
		t.Fatalf("unexpected host: %#v", host)
	}
}

func TestResolveHostSingleHostFallback(t *testing.T) {
	cfg := &config.Config{
		Hosts: map[string]*config.Host{
			"bitbucket.example.com": {
				Kind:    "dc",
				BaseURL: "https://bitbucket.example.com",
				Token:   "test-token",
			},
		},
	}
	f := newTestFactory(cfg)

	key, host, err := ResolveHost(f, "", "")
	if err != nil {
		t.Fatalf("ResolveHost returned error: %v", err)
	}
	if key != "bitbucket.example.com" {
		t.Fatalf("key = %q, want bitbucket.example.com", key)
	}
	if host == nil || host.BaseURL != "https://bitbucket.example.com" {
		t.Fatalf("unexpected host: %#v", host)
	}
}

func TestResolveHostMultipleHostsError(t *testing.T) {
	cfg := &config.Config{
		Hosts: map[string]*config.Host{
			"one.example.com": {
				Kind:    "dc",
				BaseURL: "https://one.example.com",
				Token:   "test-token",
			},
			"two.example.com": {
				Kind:    "dc",
				BaseURL: "https://two.example.com",
				Token:   "test-token",
			},
		},
	}
	f := newTestFactory(cfg)

	_, _, err := ResolveHost(f, "", "")
	if err == nil {
		t.Fatalf("expected error for multiple hosts")
	}
	if !strings.Contains(err.Error(), "multiple hosts") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestResolveHostNoHostsError(t *testing.T) {
	cfg := &config.Config{
		Hosts: map[string]*config.Host{},
	}
	f := newTestFactory(cfg)

	_, _, err := ResolveHost(f, "", "")
	if err == nil {
		t.Fatalf("expected error when no hosts configured")
	}
	if !strings.Contains(err.Error(), "no hosts configured") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestResolveContextOverridesProjectFromRemoteSSH(t *testing.T) {
	repoDir := initGitRepo(t, "ssh://git@bitbucket.example.com:7999/TEAM/sample-app.git")

	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd failed: %v", err)
	}
	if err := os.Chdir(repoDir); err != nil {
		t.Fatalf("Chdir failed: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(wd)
	})

	cfg := &config.Config{
		ActiveContext: "dev",
		Contexts: map[string]*config.Context{
			"dev": {
				Host:       "bitbucket.example.com",
				ProjectKey: "DEV",
			},
		},
		Hosts: map[string]*config.Host{
			"bitbucket.example.com": {
				Kind:    "dc",
				BaseURL: "https://bitbucket.example.com",
				Token:   "test-token",
			},
		},
	}
	f := newTestFactory(cfg)

	_, ctx, _, err := ResolveContext(f, nil, "")
	if err != nil {
		t.Fatalf("ResolveContext error: %v", err)
	}
	if ctx.ProjectKey != "TEAM" {
		t.Fatalf("project = %q, want %q", ctx.ProjectKey, "TEAM")
	}
	if ctx.DefaultRepo != "sample-app" {
		t.Fatalf("repo = %q, want %q", ctx.DefaultRepo, "sample-app")
	}
}

func TestResolveContextPicksRemoteOfActiveHost(t *testing.T) {
	const github, bitbucket = "https://github.com/", "https://bitbucket.example.com/scm/"
	tests := []struct {
		name    string
		remotes map[string]string
		want    string
	}{
		{
			name:    "GitHub origin",
			remotes: map[string]string{"origin": github + "acme/app", "bitbucket": bitbucket + "TEAM/app"},
			want:    "TEAM/app",
		},
		{
			name: "no origin or upstream",
			remotes: map[string]string{
				"a-github": github + "acme/app", "b-fork": bitbucket + "FORK/app",
				"c": bitbucket + "C/app", "d": bitbucket + "D/app", "e": bitbucket + "E/app",
				"f": bitbucket + "F/app", "g": bitbucket + "G/app", "h": bitbucket + "H/app",
			},
			want: "FORK/app",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := initGitRepo(t, "")
			var gitConfig strings.Builder
			for name, url := range tt.remotes {
				fmt.Fprintf(&gitConfig, "[remote %q]\n\turl = %s\n", name, url)
			}
			if err := os.WriteFile(filepath.Join(dir, ".git", "config"), []byte(gitConfig.String()), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Chdir(dir)

			// Repeat: the choice used to follow random map order.
			got := map[string]int{}
			for range 4 {
				f := newTestFactory(&config.Config{
					ActiveContext: "dev",
					Contexts: map[string]*config.Context{
						"dev": {Host: "bitbucket.example.com", ProjectKey: "DEV", DefaultRepo: "context-default"},
					},
					Hosts: map[string]*config.Host{
						"bitbucket.example.com": {Kind: "dc", BaseURL: "https://bitbucket.example.com", Token: "test-token"},
					},
				})
				_, ctx, _, err := ResolveContext(f, nil, "")
				if err != nil {
					t.Fatalf("ResolveContext error: %v", err)
				}
				got[ctx.ProjectKey+"/"+ctx.DefaultRepo]++
			}
			if len(got) != 1 || got[tt.want] == 0 {
				t.Fatalf("repositories chosen = %v, want only %s", got, tt.want)
			}
		})
	}
}

func TestLocatorMatchesHostAcceptsHostAsWrittenInRemote(t *testing.T) {
	host := &config.Host{Kind: "dc", BaseURL: "https://bitbucket.example.com"}
	// ssh_config maps the configured host to an address: HostName 10.1.2.3.
	loc := remote.Locator{Host: "10.1.2.3", RemoteHost: "bitbucket.example.com", Kind: "dc", ProjectKey: "TEAM", RepoSlug: "app"}

	if !LocatorMatchesHost(host, loc) {
		t.Fatalf("LocatorMatchesHost() = false, want true for remote host %q", loc.RemoteHost)
	}
}

func initGitRepo(t *testing.T, remoteURL string) string {
	t.Helper()

	dir := t.TempDir()
	runGit(t, dir, "init", ".")

	if remoteURL != "" {
		runGit(t, dir, "remote", "add", "origin", remoteURL)
	}

	return dir
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()

	cmdArgs := append([]string{"-C", dir}, args...)
	cmd := exec.Command("git", cmdArgs...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, output)
	}
}

// --- hostFromEnv tests ---

func TestHostFromEnv(t *testing.T) {
	type hostAssert struct {
		key        string
		kind       string
		baseURL    string
		username   string
		authMethod string
		token      string
	}
	tests := []struct {
		name       string
		rawURL     string
		token      string
		username   string
		authMethod string
		// wantNil: expect ("", nil, nil) — no host synthesised
		wantNil bool
		// wantErr: expect an error whose message contains this string
		wantErr string
		// wantHost: fields to assert when a host is returned
		wantHost *hostAssert
	}{
		{
			name:     "DC host synthesis",
			rawURL:   "https://bitbucket.example.com",
			token:    "test-token",
			wantHost: &hostAssert{key: "bitbucket.example.com", kind: "dc", baseURL: "https://bitbucket.example.com", authMethod: "bearer", token: "test-token"},
		},
		{
			name:     "Cloud auto-detect from bitbucket.org",
			rawURL:   "https://bitbucket.org",
			token:    "cloud-token",
			username: "test@example.com",
			wantHost: &hostAssert{key: "api.bitbucket.org", kind: "cloud", baseURL: "https://api.bitbucket.org/2.0", authMethod: "basic"},
		},
		{
			name:     "DC host with bitbucket.org in name not rewritten",
			rawURL:   "https://bitbucket.org.example.com",
			token:    "test-token",
			wantHost: &hostAssert{key: "bitbucket.org.example.com", kind: "dc", baseURL: "https://bitbucket.org.example.com"},
		},
		{
			name:     "Cloud bare api.bitbucket.org canonicalised",
			rawURL:   "api.bitbucket.org",
			token:    "cloud-token",
			username: "test@example.com",
			wantHost: &hostAssert{key: "api.bitbucket.org", kind: "cloud", baseURL: "https://api.bitbucket.org/2.0"},
		},
		{
			name:     "Cloud https://api.bitbucket.org/2.0 passthrough",
			rawURL:   "https://api.bitbucket.org/2.0",
			token:    "cloud-token",
			username: "test@example.com",
			wantHost: &hostAssert{key: "api.bitbucket.org", kind: "cloud"},
		},
		{
			name:    "no token returns nil",
			rawURL:  "https://bitbucket.example.com",
			token:   "",
			wantNil: true,
		},
		{
			name:    "no URL returns nil",
			rawURL:  "",
			token:   "test-token",
			wantNil: true,
		},
		{
			name:       "explicit bearer auth method honoured",
			rawURL:     "https://bitbucket.example.com",
			token:      "bearer-token",
			authMethod: "bearer",
			wantHost:   &hostAssert{authMethod: "bearer"},
		},
		{
			name:     "username is mapped",
			rawURL:   "https://bitbucket.example.com",
			token:    "test-token",
			username: "admin",
			wantHost: &hostAssert{username: "admin"},
		},
		{
			name:     "bare hostname gets https scheme",
			rawURL:   "bitbucket.example.com",
			token:    "test-token",
			wantHost: &hostAssert{key: "bitbucket.example.com", baseURL: "https://bitbucket.example.com"},
		},
		{
			name:     "DC defaults to bearer when no username",
			rawURL:   "https://bitbucket.example.com",
			token:    "pat-token",
			wantHost: &hostAssert{authMethod: "bearer"},
		},
		{
			name:       "DC basic without username is an error",
			rawURL:     "https://bitbucket.example.com",
			token:      "pat-token",
			authMethod: "basic",
			wantErr:    "BKT_USERNAME",
		},
		{
			name:    "Cloud without username is an error",
			rawURL:  "https://bitbucket.org",
			token:   "cloud-token",
			wantErr: "BKT_USERNAME",
		},
		{
			name:       "Cloud bearer without username is supported",
			rawURL:     "https://bitbucket.org",
			token:      "repository-access-token",
			authMethod: "bearer",
			wantHost:   &hostAssert{key: "api.bitbucket.org", kind: "cloud", authMethod: "bearer"},
		},
		{
			name:       "Cloud bearer auth method is normalized",
			rawURL:     "https://bitbucket.org",
			token:      "repository-access-token",
			authMethod: " BEARER ",
			wantHost:   &hostAssert{key: "api.bitbucket.org", kind: "cloud", authMethod: "bearer"},
		},
		{
			name:       "Cloud rejects unsupported auth method",
			rawURL:     "https://bitbucket.org",
			token:      "cloud-token",
			authMethod: "digest",
			wantErr:    "unsupported BKT_AUTH_METHOD",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(secret.EnvToken, tt.token)
			t.Setenv(secret.EnvUsername, tt.username)
			t.Setenv(secret.EnvAuthMethod, tt.authMethod)

			key, host, err := hostFromEnv(tt.rawURL)

			if tt.wantErr != "" {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("error = %v, want to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tt.wantNil {
				if key != "" || host != nil {
					t.Errorf("expected (empty, nil), got (%q, %v)", key, host)
				}
				return
			}
			if host == nil {
				t.Fatal("expected host, got nil")
			}
			a := tt.wantHost
			if a.key != "" && key != a.key {
				t.Errorf("key = %q, want %q", key, a.key)
			}
			if a.kind != "" && host.Kind != a.kind {
				t.Errorf("kind = %q, want %q", host.Kind, a.kind)
			}
			if a.baseURL != "" && host.BaseURL != a.baseURL {
				t.Errorf("baseURL = %q, want %q", host.BaseURL, a.baseURL)
			}
			if a.username != "" && host.Username != a.username {
				t.Errorf("username = %q, want %q", host.Username, a.username)
			}
			if a.authMethod != "" && host.AuthMethod != a.authMethod {
				t.Errorf("authMethod = %q, want %q", host.AuthMethod, a.authMethod)
			}
			if a.token != "" && host.Token != a.token {
				t.Errorf("token = %q, want %q", host.Token, a.token)
			}
		})
	}
}

// --- contextFromEnv tests ---

func TestContextFromEnvDC(t *testing.T) {
	t.Setenv(secret.EnvProject, "PROJ")
	t.Setenv(secret.EnvRepo, "my-repo")
	t.Setenv(secret.EnvWorkspace, "")

	ctx := contextFromEnv()
	if ctx.ProjectKey != "PROJ" {
		t.Errorf("ProjectKey = %q, want PROJ", ctx.ProjectKey)
	}
	if ctx.DefaultRepo != "my-repo" {
		t.Errorf("DefaultRepo = %q, want my-repo", ctx.DefaultRepo)
	}
	if ctx.Workspace != "" {
		t.Errorf("Workspace = %q, want empty", ctx.Workspace)
	}
}

func TestContextFromEnvCloud(t *testing.T) {
	t.Setenv(secret.EnvWorkspace, "my-workspace")
	t.Setenv(secret.EnvRepo, "my-repo")
	t.Setenv(secret.EnvProject, "")

	ctx := contextFromEnv()
	if ctx.Workspace != "my-workspace" {
		t.Errorf("Workspace = %q, want my-workspace", ctx.Workspace)
	}
	if ctx.DefaultRepo != "my-repo" {
		t.Errorf("DefaultRepo = %q, want my-repo", ctx.DefaultRepo)
	}
	if ctx.ProjectKey != "" {
		t.Errorf("ProjectKey = %q, want empty", ctx.ProjectKey)
	}
}

// --- ResolveHost env-var fallback tests ---

func TestResolveHostEnvFallbackNoHostsConfigured(t *testing.T) {
	t.Setenv(secret.EnvToken, "test-token")
	t.Setenv(secret.EnvHost, "https://bitbucket.example.com")

	f := newTestFactory(&config.Config{
		Hosts: map[string]*config.Host{},
	})

	key, host, err := ResolveHost(f, "", "")
	if err != nil {
		t.Fatalf("ResolveHost returned error: %v", err)
	}
	if key != "bitbucket.example.com" {
		t.Errorf("key = %q, want bitbucket.example.com", key)
	}
	if host == nil || host.Kind != "dc" {
		t.Errorf("unexpected host: %#v", host)
	}
	if host.Token != "test-token" {
		t.Errorf("token = %q, want test-token", host.Token)
	}
}

func TestResolveHostKeepsEnvTokenFromUnconfiguredHost(t *testing.T) {
	tests := []struct {
		name    string
		envHost string
		target  string
		hosts   map[string]*config.Host
		wantURL string // empty when the token must be refused
	}{
		{name: "host nobody configured", target: "github.com"},
		{name: "host named by BKT_HOST", target: "bitbucket.example.com", envHost: "https://bitbucket.example.com", wantURL: "https://bitbucket.example.com"},
		{name: "server configured under an alias", target: "bitbucket.example.com", hosts: map[string]*config.Host{
			"team-b": {Kind: "dc", BaseURL: "https://bitbucket.example.com"},
		}, wantURL: "https://bitbucket.example.com"},
		{name: "Bitbucket Cloud", target: "bitbucket.org", wantURL: "https://api.bitbucket.org/2.0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(secret.EnvToken, "test-token")
			t.Setenv(secret.EnvHost, tt.envHost)
			t.Setenv(secret.EnvAuthMethod, "bearer")

			_, host, err := ResolveHost(newTestFactory(&config.Config{Hosts: tt.hosts}), "", tt.target)
			if tt.wantURL == "" {
				if !errors.Is(err, errTokenSetButNoHost) {
					t.Fatalf("host = %+v, error = %v; want BKT_TOKEN refused with a hint to set BKT_HOST", host, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ResolveHost returned error: %v", err)
			}
			if host.BaseURL != tt.wantURL || host.Token != "test-token" {
				t.Errorf("host = %+v, want %s with BKT_TOKEN", host, tt.wantURL)
			}
		})
	}
}

func TestResolveHostEnvFallbackNotTriggeredWithoutToken(t *testing.T) {
	// Neither BKT_HOST nor BKT_TOKEN — generic "no hosts configured" error.
	t.Setenv(secret.EnvToken, "")
	t.Setenv(secret.EnvHost, "")

	f := newTestFactory(&config.Config{
		Hosts: map[string]*config.Host{},
	})

	_, _, err := ResolveHost(f, "", "")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "no hosts configured") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestResolveHostHostSetButNoToken(t *testing.T) {
	// BKT_HOST set but BKT_TOKEN absent — actionable hint error.
	t.Setenv(secret.EnvHost, "https://bitbucket.example.com")
	t.Setenv(secret.EnvToken, "")

	f := newTestFactory(&config.Config{
		Hosts: map[string]*config.Host{},
	})

	_, _, err := ResolveHost(f, "", "")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "BKT_TOKEN") {
		t.Errorf("expected BKT_TOKEN mention in error, got: %v", err)
	}
}

func TestResolveHostExistingConfigNotOverridden(t *testing.T) {
	t.Setenv(secret.EnvToken, "env-token")
	t.Setenv(secret.EnvHost, "https://bitbucket.example.com")

	f := newTestFactory(&config.Config{
		Hosts: map[string]*config.Host{
			"bitbucket.example.com": {
				Kind:    "dc",
				BaseURL: "https://bitbucket.example.com",
				Token:   "config-token",
			},
		},
	})

	_, host, err := ResolveHost(f, "", "")
	if err != nil {
		t.Fatalf("ResolveHost returned error: %v", err)
	}
	// BKT_TOKEN overrides stored token (existing loadHostToken behaviour), but
	// the host entry itself must come from config, not be synthesised from env.
	if host == nil {
		t.Fatal("expected host, got nil")
	}
	if host.BaseURL != "https://bitbucket.example.com" {
		t.Errorf("baseURL = %q, want https://bitbucket.example.com", host.BaseURL)
	}
}

// --- ResolveContext env-var fallback tests ---

func TestResolveContextEnvFallback(t *testing.T) {
	t.Setenv(secret.EnvToken, "test-token")
	t.Setenv(secret.EnvHost, "https://bitbucket.example.com")
	t.Setenv(secret.EnvProject, "MYPROJ")
	t.Setenv(secret.EnvRepo, "my-repo")

	f := newTestFactory(&config.Config{
		Contexts: map[string]*config.Context{},
		Hosts:    map[string]*config.Host{},
	})

	_, ctx, host, err := ResolveContext(f, nil, "")
	if err != nil {
		t.Fatalf("ResolveContext returned error: %v", err)
	}
	if host == nil || host.Kind != "dc" {
		t.Errorf("unexpected host: %#v", host)
	}
	if host.Token != "test-token" {
		t.Errorf("token = %q, want test-token", host.Token)
	}
	if ctx == nil {
		t.Fatal("expected context, got nil")
	}
	if ctx.ProjectKey != "MYPROJ" {
		t.Errorf("ProjectKey = %q, want MYPROJ", ctx.ProjectKey)
	}
	if ctx.DefaultRepo != "my-repo" {
		t.Errorf("DefaultRepo = %q, want my-repo", ctx.DefaultRepo)
	}
	if ctx.Host != "bitbucket.example.com" {
		t.Errorf("Host = %q, want bitbucket.example.com", ctx.Host)
	}
}

func TestResolveHostTokenSetButHostMissing(t *testing.T) {
	t.Setenv(secret.EnvToken, "test-token")
	t.Setenv(secret.EnvHost, "")

	f := newTestFactory(&config.Config{
		Hosts: map[string]*config.Host{},
	})

	_, _, err := ResolveHost(f, "", "")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "BKT_HOST") {
		t.Errorf("expected BKT_HOST mention in error, got: %v", err)
	}
}

func TestResolveContextPrefersSavedHostWhenEnvMatches(t *testing.T) {
	t.Setenv(secret.EnvToken, "env-token")
	t.Setenv(secret.EnvHost, "https://bitbucket.example.com")

	f := newTestFactory(&config.Config{
		// No active context, but a host entry exists with persisted fields.
		Contexts: map[string]*config.Context{},
		Hosts: map[string]*config.Host{
			"bitbucket.example.com": {
				Kind:       "dc",
				BaseURL:    "https://bitbucket.example.com",
				Username:   "alice",
				AuthMethod: "bearer",
			},
		},
	})

	_, _, host, err := ResolveContext(f, nil, "")
	if err != nil {
		t.Fatalf("ResolveContext returned error: %v", err)
	}
	// Must use the saved host, preserving Username and AuthMethod.
	if host.Username != "alice" {
		t.Errorf("Username = %q, want alice", host.Username)
	}
	if host.AuthMethod != "bearer" {
		t.Errorf("AuthMethod = %q, want bearer", host.AuthMethod)
	}
	// BKT_TOKEN is still applied via loadHostToken.
	if host.Token != "env-token" {
		t.Errorf("Token = %q, want env-token", host.Token)
	}
}

func TestResolveContextEnvOverridesSavedHostAuthFields(t *testing.T) {
	// When BKT_USERNAME or BKT_AUTH_METHOD are set, they must override the
	// values stored in the config so headless runs use the requested credentials.
	t.Setenv(secret.EnvToken, "env-token")
	t.Setenv(secret.EnvHost, "https://bitbucket.example.com")
	t.Setenv(secret.EnvUsername, "bob")
	t.Setenv(secret.EnvAuthMethod, "basic")

	f := newTestFactory(&config.Config{
		Contexts: map[string]*config.Context{},
		Hosts: map[string]*config.Host{
			"bitbucket.example.com": {
				Kind:       "dc",
				BaseURL:    "https://bitbucket.example.com",
				Username:   "alice",
				AuthMethod: "bearer",
			},
		},
	})

	_, _, host, err := ResolveContext(f, nil, "")
	if err != nil {
		t.Fatalf("ResolveContext returned error: %v", err)
	}
	if host.Username != "bob" {
		t.Errorf("Username = %q, want bob", host.Username)
	}
	if host.AuthMethod != "basic" {
		t.Errorf("AuthMethod = %q, want basic", host.AuthMethod)
	}
}

func TestResolveHostEnvOverridesSavedHostAuthFields(t *testing.T) {
	// BKT_USERNAME and BKT_AUTH_METHOD must override saved host fields in all
	// ResolveHost paths that reuse a saved config entry.
	t.Setenv(secret.EnvToken, "env-token")
	t.Setenv(secret.EnvHost, "https://bitbucket.example.com")
	t.Setenv(secret.EnvUsername, "ci-user")
	t.Setenv(secret.EnvAuthMethod, "bearer")

	f := newTestFactory(&config.Config{
		Hosts: map[string]*config.Host{
			"bitbucket.example.com": {
				Kind:       "dc",
				BaseURL:    "https://bitbucket.example.com",
				Username:   "dev-user",
				AuthMethod: "basic",
			},
			"other.example.com": {
				Kind:    "dc",
				BaseURL: "https://other.example.com",
				Token:   "other-token",
			},
		},
	})

	_, host, err := ResolveHost(f, "", "")
	if err != nil {
		t.Fatalf("ResolveHost returned error: %v", err)
	}
	if host.Username != "ci-user" {
		t.Errorf("Username = %q, want ci-user", host.Username)
	}
	if host.AuthMethod != "bearer" {
		t.Errorf("AuthMethod = %q, want bearer", host.AuthMethod)
	}
}

func TestResolveContextEnvFallbackNotTriggeredWithoutToken(t *testing.T) {
	// Neither BKT_HOST nor BKT_TOKEN — generic "no active context" error.
	t.Setenv(secret.EnvToken, "")
	t.Setenv(secret.EnvHost, "")

	f := newTestFactory(&config.Config{
		Contexts: map[string]*config.Context{},
		Hosts:    map[string]*config.Host{},
	})

	_, _, _, err := ResolveContext(f, nil, "")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "no active context") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestResolveContextHostSetButNoToken(t *testing.T) {
	// BKT_HOST set but BKT_TOKEN absent — actionable hint error.
	t.Setenv(secret.EnvHost, "https://bitbucket.example.com")
	t.Setenv(secret.EnvToken, "")

	f := newTestFactory(&config.Config{
		Contexts: map[string]*config.Context{},
		Hosts:    map[string]*config.Host{},
	})

	_, _, _, err := ResolveContext(f, nil, "")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "BKT_TOKEN") {
		t.Errorf("expected BKT_TOKEN mention in error, got: %v", err)
	}
}

func TestResolveHostEnvFallbackWithMultipleHostsMatchesSaved(t *testing.T) {
	t.Setenv(secret.EnvToken, "env-token")
	t.Setenv(secret.EnvHost, "https://bitbucket.example.com")

	f := newTestFactory(&config.Config{
		Hosts: map[string]*config.Host{
			"bitbucket.example.com": {
				Kind:       "dc",
				BaseURL:    "https://bitbucket.example.com",
				Username:   "alice",
				AuthMethod: "bearer",
			},
			"other.example.com": {
				Kind:    "dc",
				BaseURL: "https://other.example.com",
				Token:   "other-token",
			},
		},
	})

	key, host, err := ResolveHost(f, "", "")
	if err != nil {
		t.Fatalf("ResolveHost returned error: %v", err)
	}
	if key != "bitbucket.example.com" {
		t.Errorf("key = %q, want bitbucket.example.com", key)
	}
	// Saved fields must be preserved.
	if host.Username != "alice" {
		t.Errorf("Username = %q, want alice", host.Username)
	}
	if host.AuthMethod != "bearer" {
		t.Errorf("AuthMethod = %q, want bearer", host.AuthMethod)
	}
	if host.Token != "env-token" {
		t.Errorf("Token = %q, want env-token", host.Token)
	}
}

func TestResolveHostEnvFallbackWithMultipleHostsNoMatch(t *testing.T) {
	t.Setenv(secret.EnvToken, "env-token")
	t.Setenv(secret.EnvHost, "https://new.example.com")

	f := newTestFactory(&config.Config{
		Hosts: map[string]*config.Host{
			"one.example.com": {Kind: "dc", BaseURL: "https://one.example.com", Token: "t1"},
			"two.example.com": {Kind: "dc", BaseURL: "https://two.example.com", Token: "t2"},
		},
	})

	key, host, err := ResolveHost(f, "", "")
	if err != nil {
		t.Fatalf("ResolveHost returned error: %v", err)
	}
	if key != "new.example.com" {
		t.Errorf("key = %q, want new.example.com", key)
	}
	if host.Token != "env-token" {
		t.Errorf("Token = %q, want env-token", host.Token)
	}
}

func TestResolveHostEnvFallbackWithSingleHostOverride(t *testing.T) {
	t.Setenv(secret.EnvToken, "env-token")
	t.Setenv(secret.EnvHost, "https://other.example.com")

	f := newTestFactory(&config.Config{
		Hosts: map[string]*config.Host{
			"saved.example.com": {
				Kind:    "dc",
				BaseURL: "https://saved.example.com",
				Token:   "saved-token",
			},
		},
	})

	// BKT_HOST points to a different server than the one in config; the env
	// target should win (consistent with ResolveContext and default behaviour).
	key, host, err := ResolveHost(f, "", "")
	if err != nil {
		t.Fatalf("ResolveHost returned error: %v", err)
	}
	if key != "other.example.com" {
		t.Errorf("key = %q, want other.example.com", key)
	}
	if host.BaseURL != "https://other.example.com" {
		t.Errorf("baseURL = %q, want https://other.example.com", host.BaseURL)
	}
	if host.Token != "env-token" {
		t.Errorf("Token = %q, want env-token", host.Token)
	}
}

func TestLoadHostTokenEnvOverridesUsernameAndAuthMethod(t *testing.T) {
	t.Setenv(secret.EnvToken, "env-token")
	t.Setenv(secret.EnvUsername, "ci@example.com")
	t.Setenv(secret.EnvAuthMethod, "basic")

	host := &config.Host{
		Kind:       "cloud",
		BaseURL:    "https://api.bitbucket.org/2.0",
		Username:   "old-user",
		AuthMethod: "oauth",
	}

	if err := loadHostToken("bkt", "api.bitbucket.org", host); err != nil {
		t.Fatalf("loadHostToken error: %v", err)
	}
	if host.Token != "env-token" {
		t.Errorf("Token = %q, want env-token", host.Token)
	}
	if host.Username != "ci@example.com" {
		t.Errorf("Username = %q, want ci@example.com", host.Username)
	}
	if host.AuthMethod != "basic" {
		t.Errorf("AuthMethod = %q, want basic", host.AuthMethod)
	}
}

func TestLoadHostTokenOAuthRequiresBKTUsername(t *testing.T) {
	t.Setenv(secret.EnvToken, "env-token")
	t.Setenv(secret.EnvUsername, "")
	t.Setenv(secret.EnvAuthMethod, "")

	host := &config.Host{
		Kind:       "cloud",
		BaseURL:    "https://api.bitbucket.org/2.0",
		Username:   "erank_ai21",
		AuthMethod: "oauth",
	}

	err := loadHostToken("bkt", "api.bitbucket.org", host)
	if err == nil {
		t.Fatal("expected error for OAuth host without BKT_USERNAME")
	}
	if !strings.Contains(err.Error(), "BKT_USERNAME") {
		t.Errorf("error = %v, want BKT_USERNAME mention", err)
	}
}

func TestLoadHostTokenOAuthOverrideAcceptsCloudBearerWithoutUsername(t *testing.T) {
	t.Setenv(secret.EnvToken, "repository-access-token")
	t.Setenv(secret.EnvUsername, "")
	t.Setenv(secret.EnvAuthMethod, " BEARER ")

	host := &config.Host{
		Kind:       "cloud",
		BaseURL:    "https://api.bitbucket.org/2.0",
		Username:   "old-oauth-user",
		AuthMethod: "oauth",
	}

	if err := loadHostToken("bkt", "api.bitbucket.org", host); err != nil {
		t.Fatalf("loadHostToken error: %v", err)
	}
	if host.Token != "repository-access-token" {
		t.Errorf("Token = %q, want repository-access-token", host.Token)
	}
	if host.AuthMethod != "bearer" {
		t.Errorf("AuthMethod = %q, want bearer", host.AuthMethod)
	}
}

func TestLoadHostTokenOAuthBasicOverrideStillRequiresBKTUsername(t *testing.T) {
	t.Setenv(secret.EnvToken, "api-token")
	t.Setenv(secret.EnvUsername, "")
	t.Setenv(secret.EnvAuthMethod, "basic")

	host := &config.Host{
		Kind:       "cloud",
		BaseURL:    "https://api.bitbucket.org/2.0",
		Username:   "old-oauth-user",
		AuthMethod: "oauth",
	}

	err := loadHostToken("bkt", "api.bitbucket.org", host)
	if err == nil {
		t.Fatal("expected error for basic override without BKT_USERNAME")
	}
	if !strings.Contains(err.Error(), "BKT_USERNAME") {
		t.Errorf("error = %v, want BKT_USERNAME mention", err)
	}
}

// setupFileKeyring configures env vars for a file-backed keyring in a temp dir
// and returns the opened store.
func setupFileKeyring(t *testing.T) *secret.Store {
	t.Helper()
	fileDir := t.TempDir()
	t.Setenv("BKT_ALLOW_INSECURE_STORE", "1")
	t.Setenv("BKT_KEYRING_PASSPHRASE", "test-pass")
	t.Setenv("KEYRING_BACKEND", "file")
	t.Setenv("KEYRING_FILE_DIR", fileDir)
	t.Setenv(secret.EnvToken, "")

	store, err := secret.Open(
		secret.WithAllowFileFallback(true),
		secret.WithPassphrase("test-pass"),
		secret.WithFileDir(fileDir),
	)
	if err != nil {
		t.Fatalf("open file keyring: %v", err)
	}
	return store
}

func TestLoadHostTokenDetectsOAuthBlobFromKeyring(t *testing.T) {
	store := setupFileKeyring(t)

	blob := `{"access_token":"at-from-keyring","refresh_token":"rt-456","expires_at":"2099-01-01T00:00:00Z"}`
	if err := store.Set(secret.TokenKey("api.bitbucket.org"), blob); err != nil {
		t.Fatalf("store.Set: %v", err)
	}

	host := &config.Host{
		Kind:               "cloud",
		BaseURL:            "https://api.bitbucket.org/2.0",
		AllowInsecureStore: true,
	}

	if err := loadHostToken("bkt", "api.bitbucket.org", host); err != nil {
		t.Fatalf("loadHostToken: %v", err)
	}
	if host.Token != "at-from-keyring" {
		t.Errorf("Token = %q, want at-from-keyring", host.Token)
	}
	if host.AuthMethod != "oauth" {
		t.Errorf("AuthMethod = %q, want oauth", host.AuthMethod)
	}
	if host.OAuthExpiresAt.IsZero() {
		t.Error("OAuthExpiresAt should be populated")
	}
}

func TestLoadHostTokenPreservesExistingAuthMethodOnBlob(t *testing.T) {
	store := setupFileKeyring(t)

	blob := `{"access_token":"at-123","refresh_token":"rt-456","expires_at":"2099-01-01T00:00:00Z"}`
	if err := store.Set(secret.TokenKey("api.bitbucket.org"), blob); err != nil {
		t.Fatalf("store.Set: %v", err)
	}

	host := &config.Host{
		Kind:               "cloud",
		BaseURL:            "https://api.bitbucket.org/2.0",
		AuthMethod:         "oauth",
		AllowInsecureStore: true,
	}

	if err := loadHostToken("bkt", "api.bitbucket.org", host); err != nil {
		t.Fatalf("loadHostToken: %v", err)
	}
	if host.AuthMethod != "oauth" {
		t.Errorf("AuthMethod = %q, want oauth (preserved)", host.AuthMethod)
	}
}

func TestLoadHostTokenExplicitBasicTreatsJSONAsPlainToken(t *testing.T) {
	store := setupFileKeyring(t)

	stored := `{"not_oauth":true}`
	if err := store.Set(secret.TokenKey("api.bitbucket.org"), stored); err != nil {
		t.Fatalf("store.Set: %v", err)
	}

	host := &config.Host{
		Kind:               "cloud",
		BaseURL:            "https://api.bitbucket.org/2.0",
		AuthMethod:         "basic",
		AllowInsecureStore: true,
	}

	if err := loadHostToken("bkt", "api.bitbucket.org", host); err != nil {
		t.Fatalf("loadHostToken: %v", err)
	}
	if host.Token != stored {
		t.Errorf("Token = %q, want literal stored token", host.Token)
	}
	if host.AuthMethod != "basic" {
		t.Errorf("AuthMethod = %q, want basic", host.AuthMethod)
	}
}

func TestLoadHostTokenExplicitOAuthRejectsPlainToken(t *testing.T) {
	store := setupFileKeyring(t)

	if err := store.Set(secret.TokenKey("api.bitbucket.org"), "plain-token"); err != nil {
		t.Fatalf("store.Set: %v", err)
	}

	host := &config.Host{
		Kind:               "cloud",
		BaseURL:            "https://api.bitbucket.org/2.0",
		AuthMethod:         "oauth",
		AllowInsecureStore: true,
	}

	err := loadHostToken("bkt", "api.bitbucket.org", host)
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "stored OAuth token") {
		t.Errorf("error = %q, want stored OAuth token", err)
	}
}

func TestLoadHostTokenRejectsJSONMissingOAuthFields(t *testing.T) {
	store := setupFileKeyring(t)

	if err := store.Set(secret.TokenKey("api.bitbucket.org"), `{"foo":"bar"}`); err != nil {
		t.Fatalf("store.Set: %v", err)
	}

	host := &config.Host{
		Kind:               "cloud",
		BaseURL:            "https://api.bitbucket.org/2.0",
		AllowInsecureStore: true,
	}

	err := loadHostToken("bkt", "api.bitbucket.org", host)
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "looks like JSON but is not a valid OAuth token") {
		t.Errorf("error = %q, want invalid OAuth token guidance", err)
	}
}

func TestLoadHostTokenInvalidBlobFromKeyring(t *testing.T) {
	store := setupFileKeyring(t)

	if err := store.Set(secret.TokenKey("api.bitbucket.org"), "{invalid-json"); err != nil {
		t.Fatalf("store.Set: %v", err)
	}

	host := &config.Host{
		Kind:               "cloud",
		BaseURL:            "https://api.bitbucket.org/2.0",
		AllowInsecureStore: true,
	}

	err := loadHostToken("bkt", "api.bitbucket.org", host)
	if err == nil {
		t.Fatal("expected error for invalid JSON blob")
	}
	if !strings.Contains(err.Error(), "looks like JSON but is not a valid OAuth token") {
		t.Errorf("error = %q, want invalid OAuth token guidance", err)
	}
}

func TestLoadHostTokenPlainStringFromKeyring(t *testing.T) {
	store := setupFileKeyring(t)

	if err := store.Set(secret.TokenKey("bitbucket.example.com"), "plain-pat-token"); err != nil {
		t.Fatalf("store.Set: %v", err)
	}

	host := &config.Host{
		Kind:               "dc",
		BaseURL:            "https://bitbucket.example.com",
		AllowInsecureStore: true,
	}

	if err := loadHostToken("bkt", "bitbucket.example.com", host); err != nil {
		t.Fatalf("loadHostToken: %v", err)
	}
	if host.Token != "plain-pat-token" {
		t.Errorf("Token = %q, want plain-pat-token", host.Token)
	}
	if host.AuthMethod != "" {
		t.Errorf("AuthMethod = %q, want empty", host.AuthMethod)
	}
}

func TestLoadHostTokenKeyNotFoundError(t *testing.T) {
	_ = setupFileKeyring(t)

	host := &config.Host{
		Kind:               "dc",
		BaseURL:            "https://bitbucket.example.com",
		AllowInsecureStore: true,
	}

	err := loadHostToken("bkt", "bitbucket.example.com", host)
	if err == nil {
		t.Fatal("expected error for missing key")
	}
	if !strings.Contains(err.Error(), "not found") {
		t.Errorf("error = %q, want 'not found'", err)
	}
}

func TestResolveHostMultipleHostsErrorWhenNoEnvHost(t *testing.T) {
	t.Setenv(secret.EnvToken, "")
	t.Setenv(secret.EnvHost, "")

	f := newTestFactory(&config.Config{
		Hosts: map[string]*config.Host{
			"one.example.com": {Kind: "dc", BaseURL: "https://one.example.com", Token: "t1"},
			"two.example.com": {Kind: "dc", BaseURL: "https://two.example.com", Token: "t2"},
		},
	})

	_, _, err := ResolveHost(f, "", "")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "multiple hosts") {
		t.Errorf("unexpected error: %v", err)
	}
}

// --- BKT_TOKEN is scoped to BKT_HOST ---

// With an active context for host A and BKT_HOST=B plus BKT_TOKEN, bkt used
// to send B's token to host A and ignore BKT_HOST.
func TestResolveContextEnvHostWinsOverActiveContextOfAnotherHost(t *testing.T) {
	t.Setenv(secret.EnvToken, "token-for-b")
	t.Setenv(secret.EnvHost, "https://b.example.com")
	t.Setenv(secret.EnvProject, "PROJB")

	f := newTestFactory(&config.Config{
		ActiveContext: "a",
		Contexts:      map[string]*config.Context{"a": {Host: "a.example.com", ProjectKey: "PROJA"}},
		Hosts:         map[string]*config.Host{"a.example.com": {Kind: "dc", BaseURL: "https://a.example.com"}},
	})

	_, ctx, host, err := ResolveContextStatic(f, "")
	if err != nil {
		t.Fatalf("ResolveContextStatic: %v", err)
	}
	if host.BaseURL != "https://b.example.com" || host.Token != "token-for-b" {
		t.Fatalf("host = %s with token %q, want the BKT_HOST server with its token", host.BaseURL, host.Token)
	}
	if ctx.ProjectKey != "PROJB" {
		t.Fatalf("project = %q, want PROJB from the environment", ctx.ProjectKey)
	}
}

// An explicit --context for another host must not receive the token that the
// environment scopes to BKT_HOST.
func TestResolveContextRefusesEnvTokenForExplicitContextOfAnotherHost(t *testing.T) {
	t.Setenv(secret.EnvToken, "token-for-b")
	t.Setenv(secret.EnvHost, "https://b.example.com")

	f := newTestFactory(&config.Config{
		Contexts: map[string]*config.Context{"a": {Host: "a.example.com"}},
		Hosts:    map[string]*config.Host{"a.example.com": {Kind: "dc", BaseURL: "https://a.example.com"}},
	})

	_, _, _, err := ResolveContextStatic(f, "a")
	if err == nil || !strings.Contains(err.Error(), "BKT_TOKEN") || !strings.Contains(err.Error(), "b.example.com") {
		t.Fatalf("error = %v, want a refusal that names BKT_TOKEN and b.example.com", err)
	}
}

// The same rule for commands that resolve only a host.
func TestResolveHostEnvHostWinsOverActiveContextOfAnotherHost(t *testing.T) {
	t.Setenv(secret.EnvToken, "token-for-b")
	t.Setenv(secret.EnvHost, "https://b.example.com")

	f := newTestFactory(&config.Config{
		ActiveContext: "a",
		Contexts:      map[string]*config.Context{"a": {Host: "a.example.com"}},
		Hosts:         map[string]*config.Host{"a.example.com": {Kind: "dc", BaseURL: "https://a.example.com"}},
	})

	_, host, err := ResolveHost(f, "", "")
	if err != nil {
		t.Fatalf("ResolveHost: %v", err)
	}
	if host.BaseURL != "https://b.example.com" || host.Token != "token-for-b" {
		t.Fatalf("host = %s with token %q, want the BKT_HOST server with its token", host.BaseURL, host.Token)
	}
}

// The same server written with another letter case, an explicit default
// port, or (for Cloud) no base URL at all is not "another host": the active
// context and its defaults stay in force.
func TestResolveContextKeepsActiveContextWhenEnvHostIsTheSameServer(t *testing.T) {
	tests := []struct {
		name, envHost string
		host          config.Host
	}{
		{"letter case", "https://bitbucket.corp.com", config.Host{Kind: "dc", BaseURL: "https://Bitbucket.Corp.com"}},
		{"default port", "https://bitbucket.corp.com:443", config.Host{Kind: "dc", BaseURL: "https://bitbucket.corp.com"}},
		{"cloud without base URL", "https://bitbucket.org", config.Host{Kind: "cloud", Username: "me@example.com"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(secret.EnvToken, "env-token")
			t.Setenv(secret.EnvHost, tt.envHost)
			t.Setenv(secret.EnvUsername, "")
			host := tt.host
			f := newTestFactory(&config.Config{
				ActiveContext: "work",
				Contexts:      map[string]*config.Context{"work": {Host: "main", ProjectKey: "PROJ", Workspace: "ws"}},
				Hosts:         map[string]*config.Host{"main": &host},
			})

			name, ctx, _, err := ResolveContextStatic(f, "")
			if err != nil {
				t.Fatalf("ResolveContextStatic: %v", err)
			}
			if name != "work" || ctx.ProjectKey != "PROJ" {
				t.Fatalf("context = %q (project %q), want the active context work", name, ctx.ProjectKey)
			}
		})
	}
}

func TestLoginTarget(t *testing.T) {
	cloud := "https://api.bitbucket.org/2.0"
	tests := []struct {
		name string
		key  string
		host *config.Host
		want string
	}{
		{"server key", "api.bitbucket.org", &config.Host{BaseURL: cloud}, cloud},
		{"alias", "team-b", &config.Host{BaseURL: cloud}, cloud + " --alias team-b"},
		{"dc with port", "bb.example.com:7990", &config.Host{BaseURL: "https://bb.example.com:7990"}, "https://bb.example.com:7990"},
		{"no base url", "team-b", &config.Host{}, "team-b"},
		{"nil host", "team-b", nil, "team-b"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := LoginTarget(tt.key, tt.host); got != tt.want {
				t.Errorf("LoginTarget = %q, want %q", got, tt.want)
			}
		})
	}
}
