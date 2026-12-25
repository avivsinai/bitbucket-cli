package cmdutil

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/avivsinai/bitbucket-cli/internal/config"
	"github.com/avivsinai/bitbucket-cli/internal/remote"
	"github.com/avivsinai/bitbucket-cli/internal/secret"
	"github.com/avivsinai/bitbucket-cli/pkg/oauth"
)

// ResolveContext fetches the context and host configuration given an optional
// override name (typically provided via --context). When the override is empty
// the active context from the config file is used.
func ResolveContext(f *Factory, cmd *cobra.Command, override string) (string, *config.Context, *config.Host, error) {
	return resolveContext(f, override, true)
}

// ResolveContextStatic resolves a context exactly like ResolveContext but
// never derives defaults from the current working directory's git remotes.
// Long-running consumers (the MCP server) use it so the effective target
// cannot depend on spawn cwd.
func ResolveContextStatic(f *Factory, override string) (string, *config.Context, *config.Host, error) {
	return resolveContext(f, override, false)
}

func resolveContext(f *Factory, override string, remoteDefaults bool) (string, *config.Context, *config.Host, error) {
	cfg, err := f.ResolveConfig()
	if err != nil {
		return "", nil, nil, err
	}

	contextName := override
	if contextName == "" {
		contextName = cfg.ActiveContext
		if envTargetsAnotherHost(cfg, contextName) {
			contextName = ""
		}
	}

	if contextName == "" {
		envKey, envHost, envErr := hostFromEnv(os.Getenv(secret.EnvHost))
		if envErr != nil {
			return "", nil, nil, fmt.Errorf("BKT_HOST: %w", envErr)
		}
		if envHost != nil {
			// Prefer the saved host entry when config already has one for this
			// key — it preserves persisted fields (username, auth_method, etc.)
			// that the synthesized host would silently drop.
			if saved, ok := cfg.Hosts[envKey]; ok {
				h, err := mergeEnvHost(f.ExecutableName, envKey, *saved)
				if err != nil {
					return "", nil, nil, err
				}
				envHost = h
			}
			ctx := contextFromEnv()
			ctx.Host = envKey
			if remoteDefaults {
				applyRemoteDefaults(ctx, envHost)
			}
			return "", ctx, envHost, nil
		}
		if secret.TokenFromEnv() != "" {
			return "", nil, nil, errTokenSetButNoHost
		}
		if os.Getenv(secret.EnvHost) != "" {
			return "", nil, nil, errHostSetButNoToken
		}
		return "", nil, nil, fmt.Errorf("no active context; run `%s context use <name>`", f.ExecutableName)
	}

	ctx, err := cfg.Context(contextName)
	if err != nil {
		return "", nil, nil, err
	}

	if ctx.Host == "" {
		return "", nil, nil, fmt.Errorf("context %q has no host configured", contextName)
	}

	host, err := cfg.Host(ctx.Host)
	if err != nil {
		return "", nil, nil, err
	}

	if err := loadHostToken(f.ExecutableName, ctx.Host, host); err != nil {
		return "", nil, nil, err
	}

	if remoteDefaults {
		applyRemoteDefaults(ctx, host)
	}

	return contextName, ctx, host, nil
}

// ResolveHost locates a host configuration using optional context or host overrides.
// When neither override is provided it falls back to the active context, then to a
// single configured host. This enables commands to function prior to context setup.
func ResolveHost(f *Factory, contextOverride, hostOverride string) (string, *config.Host, error) {
	cfg, err := f.ResolveConfig()
	if err != nil {
		return "", nil, err
	}

	hostIdentifier := strings.TrimSpace(hostOverride)
	if hostIdentifier != "" {
		if host, ok := cfg.Hosts[hostIdentifier]; ok {
			if err := loadHostToken(f.ExecutableName, hostIdentifier, host); err != nil {
				return "", nil, err
			}
			return hostIdentifier, host, nil
		}

		baseURL, err := NormalizeBaseURL(hostIdentifier)
		if err == nil {
			if key, err := HostKeyFromURL(baseURL); err == nil {
				if host, ok := cfg.Hosts[key]; ok {
					if err := loadHostToken(f.ExecutableName, key, host); err != nil {
						return "", nil, err
					}
					return key, host, nil
				}
			}
		}

		envKey, envHost, envErr := hostFromEnv(hostIdentifier)
		if envErr != nil {
			return "", nil, fmt.Errorf("--host %q: %w", hostIdentifier, envErr)
		}
		if envHost != nil {
			target := configHostKey(envKey, envHost)
			if err := checkEnvTokenScope(target); err != nil {
				return "", nil, err
			}
			// The identifier can come from a git remote or a repository URL, so
			// it alone does not entitle a server to BKT_TOKEN.
			if strings.TrimSpace(os.Getenv(secret.EnvHost)) == "" && envHost.Kind != "cloud" && !serverConfigured(cfg, target) {
				return "", nil, fmt.Errorf("host %q is not configured: %w", hostIdentifier, errTokenSetButNoHost)
			}
			return envKey, envHost, nil
		}
		return "", nil, fmt.Errorf("host %q not found; run `%s auth login` first", hostIdentifier, f.ExecutableName)
	}

	contextName := strings.TrimSpace(contextOverride)
	if contextName == "" {
		contextName = cfg.ActiveContext
		if envTargetsAnotherHost(cfg, contextName) {
			contextName = ""
		}
	}
	if contextName != "" {
		ctx, err := cfg.Context(contextName)
		if err != nil {
			return "", nil, err
		}
		if ctx.Host == "" {
			return "", nil, fmt.Errorf("context %q has no host configured", contextName)
		}
		host, err := cfg.Host(ctx.Host)
		if err != nil {
			return "", nil, err
		}
		if err := loadHostToken(f.ExecutableName, ctx.Host, host); err != nil {
			return "", nil, err
		}
		return ctx.Host, host, nil
	}

	switch len(cfg.Hosts) {
	case 0:
		envKey, envHost, envErr := hostFromEnv(os.Getenv(secret.EnvHost))
		if envErr != nil {
			return "", nil, fmt.Errorf("BKT_HOST: %w", envErr)
		}
		if envHost != nil {
			return envKey, envHost, nil
		}
		if secret.TokenFromEnv() != "" {
			return "", nil, errTokenSetButNoHost
		}
		if os.Getenv(secret.EnvHost) != "" {
			return "", nil, errHostSetButNoToken
		}
		return "", nil, fmt.Errorf("no hosts configured; run `%s auth login` first", f.ExecutableName)
	case 1:
		// BKT_HOST may target a different server than the single saved host;
		// honour it for consistency with the ResolveContext and default paths.
		envKey, envHost, envErr := hostFromEnv(os.Getenv(secret.EnvHost))
		if envErr != nil {
			return "", nil, fmt.Errorf("BKT_HOST: %w", envErr)
		}
		if envHost != nil {
			if saved, ok := cfg.Hosts[envKey]; ok {
				h, err := mergeEnvHost(f.ExecutableName, envKey, *saved)
				if err != nil {
					return "", nil, err
				}
				return envKey, h, nil
			}
			return envKey, envHost, nil
		}
		for key, host := range cfg.Hosts {
			if err := loadHostToken(f.ExecutableName, key, host); err != nil {
				return "", nil, err
			}
			return key, host, nil
		}
	default:
		// BKT_HOST disambiguates among multiple configured hosts.
		envKey, envHost, envErr := hostFromEnv(os.Getenv(secret.EnvHost))
		if envErr != nil {
			return "", nil, fmt.Errorf("BKT_HOST: %w", envErr)
		}
		if envHost != nil {
			if saved, ok := cfg.Hosts[envKey]; ok {
				h, err := mergeEnvHost(f.ExecutableName, envKey, *saved)
				if err != nil {
					return "", nil, err
				}
				return envKey, h, nil
			}
			return envKey, envHost, nil
		}
		if os.Getenv(secret.EnvHost) != "" {
			return "", nil, errHostSetButNoToken
		}
		var keys []string
		for key := range cfg.Hosts {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		return "", nil, fmt.Errorf("multiple hosts configured (%s); specify --host or --context", strings.Join(keys, ", "))
	}

	return "", nil, fmt.Errorf("failed to resolve host configuration")
}

// FlagValue returns the value for the named flag if it exists.
func FlagValue(cmd *cobra.Command, name string) string {
	flag := cmd.Flags().Lookup(name)
	if flag == nil {
		return ""
	}
	return flag.Value.String()
}

// mergeEnvHost returns a copy of base with BKT_TOKEN, BKT_USERNAME, and
// BKT_AUTH_METHOD applied. The caller's map entry is never mutated because
// base is passed by value; the returned pointer is a fresh allocation.
func mergeEnvHost(executable, key string, base config.Host) (*config.Host, error) {
	h := base
	if err := loadHostToken(executable, key, &h); err != nil {
		return nil, err
	}
	if u := strings.TrimSpace(os.Getenv(secret.EnvUsername)); u != "" {
		h.Username = u
	}
	if m := strings.ToLower(strings.TrimSpace(os.Getenv(secret.EnvAuthMethod))); m != "" {
		h.AuthMethod = m
	}
	return &h, nil
}

// IsHostAlias reports whether a configured host is stored under a key other
// than its server's own key, so that one server can have several entries with
// their own credentials.
func IsHostAlias(hostKey string, host *config.Host) bool {
	if host == nil || host.BaseURL == "" {
		return false
	}
	key, err := HostKeyFromURL(host.BaseURL)
	return err == nil && key != hostKey
}

// LoginTarget returns the arguments to `bkt auth login` that store the
// credentials of a configured host again: its base URL, and --alias when the
// host is an alias.
func LoginTarget(hostKey string, host *config.Host) string {
	if host == nil || host.BaseURL == "" {
		return hostKey
	}
	if IsHostAlias(hostKey, host) {
		return host.BaseURL + " --alias " + hostKey
	}
	return host.BaseURL
}

func loadHostToken(executable, hostKey string, host *config.Host) error {
	if host == nil {
		return fmt.Errorf("host %q not configured", hostKey)
	}

	// BKT_TOKEN applies to every host unless BKT_HOST scopes it to one. For
	// multi-host setups where each host needs a different token, use the
	// keyring instead.
	if envToken := secret.TokenFromEnv(); envToken != "" {
		if err := checkEnvTokenScope(configHostKey(hostKey, host)); err != nil {
			return err
		}
		host.Token = envToken
		// Apply BKT_USERNAME and BKT_AUTH_METHOD so that OAuth-saved hosts
		// (where Username is a Bitbucket ID, not an email) work correctly
		// when overridden with a Cloud API token or resource access token.
		requiresCloudUsername := host.AuthMethod == "oauth" && host.Kind == "cloud"
		if m := strings.ToLower(strings.TrimSpace(os.Getenv(secret.EnvAuthMethod))); m != "" {
			host.AuthMethod = m
			requiresCloudUsername = requiresCloudUsername && m != "bearer"
		}
		if u := strings.TrimSpace(os.Getenv(secret.EnvUsername)); u != "" {
			host.Username = u
		} else if requiresCloudUsername {
			return fmt.Errorf("BKT_USERNAME is required when overriding an OAuth-authenticated Cloud host with BKT_TOKEN; set BKT_USERNAME to your Atlassian account email")
		}
		return nil
	}

	if host.Token != "" {
		return nil
	}

	opts := []secret.Option{}
	if host.AllowInsecureStore {
		opts = append(opts, secret.WithAllowFileFallback(true))
	}

	store, err := secret.Open(opts...)
	if err != nil {
		if secret.IsNoKeyringError(err) {
			return fmt.Errorf("no OS keychain backend available for host %q; rerun `%s auth login %s --allow-insecure-store` or set BKT_ALLOW_INSECURE_STORE=1: %w", hostKey, executable, LoginTarget(hostKey, host), err)
		}
		return err
	}

	token, err := store.Get(secret.TokenKey(hostKey))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("credentials for host %q not found; run `%s auth login %s`", hostKey, executable, LoginTarget(hostKey, host))
		}
		return err
	}

	switch host.AuthMethod {
	case "oauth":
		tok, parseErr := oauth.Unmarshal(token)
		if parseErr != nil {
			return fmt.Errorf("stored OAuth token for host %q is invalid: %w", hostKey, parseErr)
		}
		host.Token = tok.AccessToken
		host.OAuthExpiresAt = tok.ExpiresAt
		return nil
	case "basic", "bearer":
		host.Token = token
		return nil
	}

	if oauth.IsTokenBlob(token) {
		tok, parseErr := oauth.Unmarshal(token)
		if parseErr != nil {
			return fmt.Errorf("stored OAuth token for host %q is invalid: %w", hostKey, parseErr)
		}
		host.Token = tok.AccessToken
		host.AuthMethod = "oauth"
		host.OAuthExpiresAt = tok.ExpiresAt
		return nil
	}
	if strings.HasPrefix(strings.TrimSpace(token), "{") {
		return fmt.Errorf("stored credential for host %q looks like JSON but is not a valid OAuth token; run `%s auth login %s` to replace it", hostKey, executable, LoginTarget(hostKey, host))
	}

	host.Token = token
	return nil
}

// errTokenSetButNoHost is returned when BKT_TOKEN is set but BKT_HOST is not.
var errTokenSetButNoHost = errors.New("BKT_TOKEN is set but BKT_HOST is not; set BKT_HOST to the Bitbucket server URL")

// errHostSetButNoToken is returned when BKT_HOST is set but BKT_TOKEN is not.
var errHostSetButNoToken = errors.New("BKT_HOST is set but BKT_TOKEN is not; did you forget to set BKT_TOKEN?")

// hostFromEnv synthesises an ephemeral *config.Host from environment variables.
// rawURL may be a full URL or bare hostname; it is normalised internally.
// Returns ("", nil, nil) when BKT_TOKEN or rawURL is empty — the caller should
// fall through to its original error path in that case.
func hostFromEnv(rawURL string) (string, *config.Host, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return "", nil, nil
	}
	token := secret.TokenFromEnv()
	if token == "" {
		return "", nil, nil
	}

	baseURL, isCloud, err := envBaseURL(rawURL)
	if err != nil {
		return "", nil, err
	}

	key, err := HostKeyFromURL(baseURL)
	if err != nil {
		return "", nil, err
	}

	kind := "dc"
	if isCloud {
		kind = "cloud"
	}

	username := strings.TrimSpace(os.Getenv(secret.EnvUsername))
	authMethod := strings.ToLower(strings.TrimSpace(os.Getenv(secret.EnvAuthMethod)))

	if isCloud {
		// User API tokens use basic auth with an Atlassian account email, while
		// repository, project, and workspace access tokens use bearer auth.
		if authMethod == "" {
			authMethod = "basic"
		}
		if authMethod != "basic" && authMethod != "bearer" {
			return "", nil, fmt.Errorf("unsupported BKT_AUTH_METHOD %q; use basic or bearer", authMethod)
		}
		if authMethod == "basic" && username == "" {
			return "", nil, fmt.Errorf("BKT_USERNAME is required for Bitbucket Cloud; set it to your Atlassian account email")
		}
	} else {
		// DC: default to bearer when no username is available so that PAT-only
		// headless flows work without requiring BKT_AUTH_METHOD=bearer.
		if authMethod == "" && username == "" {
			authMethod = "bearer"
		}
		if authMethod == "basic" && username == "" {
			return "", nil, fmt.Errorf("BKT_AUTH_METHOD=basic requires BKT_USERNAME; set BKT_USERNAME or use BKT_AUTH_METHOD=bearer for token-only auth")
		}
	}

	return key, &config.Host{
		Kind:       kind,
		BaseURL:    baseURL,
		Username:   username,
		AuthMethod: authMethod,
		Token:      token,
	}, nil
}

// envBaseURL normalises a BKT_HOST value to the base URL bkt calls, and says
// whether it names Bitbucket Cloud.
func envBaseURL(rawURL string) (string, bool, error) {
	baseURL, err := NormalizeBaseURL(rawURL)
	if err != nil {
		return "", false, err
	}

	// Canonicalise Bitbucket Cloud base URLs to the API origin.
	// Exact hostname matching avoids false positives for DC hosts whose names
	// happen to contain or end with "bitbucket.org" (e.g. bitbucket.org.corp.com).
	hostname := hostHostname(baseURL)
	isCloud := hostname == "bitbucket.org" || hostname == "api.bitbucket.org"
	if isCloud {
		// Covers: https://bitbucket.org, https://api.bitbucket.org (bare, no /2.0),
		// and https://api.bitbucket.org/2.0 (no-op rewrite).
		baseURL = "https://api.bitbucket.org/2.0"
	}
	return baseURL, isCloud, nil
}

// envHostKey returns the host key that BKT_HOST names, or "" when BKT_HOST is
// unset. Unlike hostFromEnv it needs no token and checks no auth settings.
func envHostKey() (string, error) {
	rawURL := strings.TrimSpace(os.Getenv(secret.EnvHost))
	if rawURL == "" {
		return "", nil
	}
	baseURL, _, err := envBaseURL(rawURL)
	if err != nil {
		return "", err
	}
	return serverKey(baseURL)
}

// configHostKey returns the key of the server a configured host points at.
// Config keys are free text in hand-written files, so the base URL decides.
func configHostKey(hostKey string, host *config.Host) string {
	if host != nil {
		if key, err := serverKey(host.BaseURL); err == nil {
			return key
		}
		// A Cloud host without a base URL is sent to the Cloud API.
		if host.BaseURL == "" && host.Kind == "cloud" {
			return "api.bitbucket.org"
		}
	}
	return hostKey
}

// serverConfigured reports whether any configured host, under its own key or an
// alias, points at the server with the given key.
func serverConfigured(cfg *config.Config, server string) bool {
	for key, host := range cfg.Hosts {
		if configHostKey(key, host) == server {
			return true
		}
	}
	return false
}

// serverKey identifies the server a base URL points at: the lower-case host
// name, plus the port when it is not the default port of the scheme. Two
// spellings of one server compare equal.
func serverKey(baseURL string) (string, error) {
	u, err := url.Parse(baseURL)
	if err != nil {
		return "", err
	}
	if u.Host == "" {
		return "", fmt.Errorf("invalid base URL %q", baseURL)
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if port == "" || (port == "443" && u.Scheme == "https") || (port == "80" && u.Scheme == "http") {
		return host, nil
	}
	return net.JoinHostPort(host, port), nil
}

// EnvTokenAppliesTo reports whether BKT_TOKEN is the credential for the given
// host: it is set, and BKT_HOST, when set, names that host's server.
func EnvTokenAppliesTo(hostKey string, host *config.Host) bool {
	return secret.TokenFromEnv() != "" && checkEnvTokenScope(configHostKey(hostKey, host)) == nil
}

// checkEnvTokenScope refuses to use BKT_TOKEN for targetKey when BKT_HOST
// names a different server.
func checkEnvTokenScope(targetKey string) error {
	envKey, err := envHostKey()
	if err != nil {
		return fmt.Errorf("BKT_HOST: %w", err)
	}
	if envKey != "" && envKey != targetKey {
		return fmt.Errorf("BKT_TOKEN is set for BKT_HOST (%s) and is not sent to %s; target %s, or unset BKT_HOST and BKT_TOKEN to use the stored credentials", envKey, targetKey, envKey)
	}
	return nil
}

// envTargetsAnotherHost reports whether BKT_HOST and BKT_TOKEN name a server
// other than the one the given context uses. The environment then wins over
// the context: BKT_TOKEN belongs to BKT_HOST and must not go anywhere else.
func envTargetsAnotherHost(cfg *config.Config, contextName string) bool {
	if contextName == "" || secret.TokenFromEnv() == "" {
		return false
	}
	envKey, err := envHostKey()
	if err != nil || envKey == "" {
		return false
	}
	ctx, err := cfg.Context(contextName)
	if err != nil {
		return false
	}
	host, err := cfg.Host(ctx.Host)
	if err != nil {
		return false
	}
	return envKey != configHostKey(ctx.Host, host)
}

// contextFromEnv builds an ephemeral *config.Context from environment variables.
// It is always non-nil; fields are empty strings when the vars are unset.
func contextFromEnv() *config.Context {
	return &config.Context{
		ProjectKey:  strings.TrimSpace(os.Getenv(secret.EnvProject)),
		Workspace:   strings.TrimSpace(os.Getenv(secret.EnvWorkspace)),
		DefaultRepo: strings.TrimSpace(os.Getenv(secret.EnvRepo)),
	}
}

func applyRemoteDefaults(ctx *config.Context, host *config.Host) {
	if ctx == nil || host == nil {
		return
	}

	wd, err := os.Getwd()
	if err != nil {
		return
	}

	remotes, err := remote.ListRemotes(wd)
	if err != nil {
		return
	}
	_, loc, err := remote.Find(remotes, func(loc remote.Locator) bool { return LocatorMatchesHost(host, loc) })
	if err != nil {
		return
	}

	if loc.RepoSlug != "" {
		ctx.DefaultRepo = loc.RepoSlug
	}

	if host.Kind == "cloud" && loc.Workspace != "" {
		ctx.Workspace = loc.Workspace
	}

	if host.Kind == "dc" && loc.ProjectKey != "" {
		ctx.ProjectKey = loc.ProjectKey
	}
}

// LocatorMatchesHost reports whether a remote locator points at the same
// server as the supplied host configuration.
func LocatorMatchesHost(host *config.Host, loc remote.Locator) bool {
	if host == nil {
		return false
	}

	switch host.Kind {
	case "cloud":
		return loc.Kind == "cloud" && strings.EqualFold(loc.Host, "bitbucket.org")
	case "dc":
		if loc.Kind != "dc" {
			return false
		}
		// Accept the host as written in the remote too, so an ssh_config
		// HostName (an IP or internal name) does not hide the configured host.
		baseHost := hostHostname(host.BaseURL)
		return baseHost != "" && (strings.EqualFold(baseHost, hostHostname(loc.Host)) ||
			strings.EqualFold(baseHost, loc.RemoteHost))
	default:
		return false
	}
}

func hostHostname(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err == nil && u.Host != "" {
		raw = u.Host
	}
	raw = strings.Trim(raw, "[]")
	if raw == "" {
		return ""
	}
	if strings.Contains(raw, ":") {
		if host, _, err := net.SplitHostPort(raw); err == nil {
			raw = host
		}
	}
	return strings.ToLower(raw)
}

// FirstNonEmpty returns the first non-empty string value.
func FirstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// ResolveCloudRepo resolves workspace and repository for Cloud commands.
func ResolveCloudRepo(f *Factory, cmd *cobra.Command, workspaceOverride, repoOverride string) (string, string, *config.Host, error) {
	_, ctxCfg, host, err := ResolveContext(f, cmd, FlagValue(cmd, "context"))
	if err != nil {
		return "", "", nil, err
	}
	if host.Kind != "cloud" {
		return "", "", nil, fmt.Errorf("command supports Bitbucket Cloud contexts only")
	}
	workspace := FirstNonEmpty(workspaceOverride, ctxCfg.Workspace)
	repo := FirstNonEmpty(repoOverride, ctxCfg.DefaultRepo)
	if workspace == "" || repo == "" {
		return "", "", nil, fmt.Errorf("context must supply workspace and repo; use --workspace/--repo if needed")
	}
	return workspace, repo, host, nil
}
