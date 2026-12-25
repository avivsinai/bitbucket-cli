package secret

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/99designs/keyring"
)

const serviceName = "bkt"

const (
	// EnvToken is the environment variable for runtime token injection.
	// When set, it bypasses the keyring entirely.
	EnvToken = "BKT_TOKEN"

	// EnvHost is the Bitbucket server base URL for headless / config-free use.
	// Must be set alongside BKT_TOKEN to enable env-var–driven host resolution.
	EnvHost = "BKT_HOST"
	// EnvUsername is the username for basic authentication in headless mode.
	EnvUsername = "BKT_USERNAME"
	// EnvAuthMethod overrides the authentication method ("basic" or "bearer")
	// when using BKT_TOKEN without a config file.
	EnvAuthMethod = "BKT_AUTH_METHOD"
	// EnvProject is the default Data Center project key in headless mode.
	EnvProject = "BKT_PROJECT"
	// EnvWorkspace is the default Bitbucket Cloud workspace in headless mode.
	EnvWorkspace = "BKT_WORKSPACE"
	// EnvRepo is the default repository slug in headless mode.
	EnvRepo = "BKT_REPO"

	envAllowInsecure = "BKT_ALLOW_INSECURE_STORE"
	envPassphrase    = "BKT_KEYRING_PASSPHRASE"
	envTimeout       = "BKT_KEYRING_TIMEOUT"
	// envKeyringCollection overrides the Secret Service collection used by the
	// keyring backend. It maps to keyring's LibSecretCollectionName, which is
	// only consulted by the Linux Secret Service backend and ignored on macOS
	// and Windows. Unset by default so the backend falls back to ServiceName.
	envKeyringCollection = "BKT_KEYRING_COLLECTION"
	envBackend           = "KEYRING_BACKEND"
	envFileDir           = "KEYRING_FILE_DIR"
)

// defaultKeyringCollection is injected at build time with -ldflags -X, letting a
// packager bake in the collection its Secret Service provider auto-unlocks so the
// CLI does not depend on an env var reaching every shell. Empty by default so
// stock builds still fall back to ServiceName.
var defaultKeyringCollection string

const (
	keyringTimeoutHeadless    = 3 * time.Second
	keyringTimeoutInteractive = 60 * time.Second
)

// ErrKeyringTimeout indicates a keyring operation timed out.
var ErrKeyringTimeout = errors.New("keyring operation timed out")

// TokenFromEnv returns the value of BKT_TOKEN if set, or empty string.
func TokenFromEnv() string {
	return strings.TrimSpace(os.Getenv(EnvToken))
}

// IsHeadless returns true if the environment is likely unable to handle keyring
// unlock prompts without hanging.
//
// On Linux this specifically targets SSH sessions without X11/Wayland forwarding,
// and other environments without a display or D-Bus session (cron/containers).
// On macOS/Windows, DISPLAY/DBus heuristics don't apply, so we treat SSH and
// CI sessions as headless to fail fast.
func IsHeadless() bool {
	// SSH session without display forwarding - this is the main hang case
	isSSH := os.Getenv("SSH_TTY") != "" || os.Getenv("SSH_CLIENT") != "" || os.Getenv("SSH_CONNECTION") != ""
	if isSSH {
		// On non-Linux platforms DISPLAY/Wayland doesn't indicate GUI availability.
		if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
			return true
		}
		hasDisplay := os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != ""
		return !hasDisplay
	}

	// On macOS and Windows, local terminals can show GUI prompts without DISPLAY/DBus.
	// Treat CI/non-interactive sessions as headless to fail fast.
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return envEnabled(os.Getenv("CI"))
	}

	hasDisplay := os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != ""
	hasDBus := os.Getenv("DBUS_SESSION_BUS_ADDRESS") != ""

	// No display AND no D-Bus session (container, cron, systemd service, etc.)
	// If D-Bus is available, keyring may work without GUI prompts.
	return !hasDisplay && !hasDBus
}

func keyringTimeout() time.Duration {
	if d, ok := parseTimeoutEnv(strings.TrimSpace(os.Getenv(envTimeout))); ok {
		return d
	}
	if IsHeadless() {
		return keyringTimeoutHeadless
	}
	return keyringTimeoutInteractive
}

func parseTimeoutEnv(raw string) (time.Duration, bool) {
	if raw == "" {
		return 0, false
	}

	// Accept both Go-style duration values (e.g. "60s", "2m") and plain seconds ("60").
	if d, err := time.ParseDuration(raw); err == nil {
		if d > 0 {
			return d, true
		}
		return 0, false
	}

	secs, err := strconv.Atoi(raw)
	if err != nil || secs <= 0 {
		return 0, false
	}
	return time.Duration(secs) * time.Second, true
}

func timeoutHint() string {
	if IsHeadless() {
		return fmt.Sprintf("keyring prompt may be blocked (headless/SSH environment?), or another bkt process may hold the keyring. Set %s to bypass the keyring, or keep %s=file and %s=1 set and log in again to use the encrypted file store", EnvToken, envBackend, envAllowInsecure)
	}
	return fmt.Sprintf("keyring prompt may need more time, or another bkt process may hold the keyring. Increase timeout via %s (e.g. 60s or 2m)", envTimeout)
}

// Store wraps access to the configured keyring backend.
type Store struct {
	kr           keyring.Keyring
	maxChunkSize int // 0 means the backend has no blob-size limit
	// fileStore marks the encrypted file backend, which does not need the lock
	// that serializes access to the macOS Keychain.
	fileStore bool
}

type openOptions struct {
	allowFile       bool
	passphrase      string
	allowedBackends []keyring.BackendType
	fileDir         string
}

// Option customises how the secret store is opened.
type Option func(*openOptions)

// WithAllowFileFallback permits the encrypted file backend when no native
// keyring backend is available.
func WithAllowFileFallback(enable bool) Option {
	return func(o *openOptions) {
		o.allowFile = enable
	}
}

// WithPassphrase supplies a passphrase for the encrypted file backend.
func WithPassphrase(pass string) Option {
	return func(o *openOptions) {
		if pass != "" {
			o.passphrase = pass
		}
	}
}

// WithFileDir sets the directory for the encrypted file backend.
func WithFileDir(dir string) Option {
	return func(o *openOptions) {
		if dir != "" {
			o.fileDir = dir
		}
	}
}

// Open initialises the keyring-backed secret store.
func Open(opts ...Option) (*Store, error) {
	cfg, err := buildConfig(opts...)
	if err != nil {
		return nil, err
	}

	kr, err := openKeyringWithTimeout(cfg)
	if err != nil {
		if errors.Is(err, ErrKeyringTimeout) {
			return nil, fmt.Errorf("open keyring: %w; %s", err, timeoutHint())
		}
		if errors.Is(err, keyring.ErrNoAvailImpl) && !usesFileBackend(cfg.AllowedBackends) {
			return nil, fmt.Errorf("open keyring: %w (set %s=1 or rerun with --allow-insecure-store to permit encrypted file fallback)", err, envAllowInsecure)
		}
		return nil, fmt.Errorf("open keyring: %w", err)
	}

	return &Store{
		kr:           kr,
		maxChunkSize: chunkSizeForBackends(cfg.AllowedBackends),
		fileStore:    len(cfg.AllowedBackends) > 0 && cfg.AllowedBackends[0] == keyring.FileBackend,
	}, nil
}

// buildConfig assembles the keyring.Config the same way Open does, without
// actually opening the backend. Exposed for tests that need to assert
// platform-specific defaults such as the darwin Keychain trust flags.
func buildConfig(opts ...Option) (keyring.Config, error) {
	cfg := keyring.Config{
		ServiceName: serviceName,
	}

	if runtime.GOOS == "darwin" {
		// KeychainTrustApplication makes 99designs/keyring call SecAccessCreate
		// with a nil TrustedApplications list when creating new items, which
		// tells Keychain Services to trust the calling binary. Without this we
		// pass an empty slice, which forces a prompt on every access.
		//
		// KeychainAccessibleWhenUnlocked is set alongside for forward
		// compatibility. It maps to kSecAttrAccessible, which Apple documents
		// as applying only to data-protection keychain items or synchronizable
		// items — so in the file-based Keychain path 99designs/keyring uses
		// today it is a no-op. Harmless to set; keeps us ready if the backend
		// migrates to the data-protection keychain.
		//
		// The trust flag alone does not stop re-prompts after `brew upgrade
		// bkt` — that requires a stable Designated Requirement and a stable
		// Keychain partition ID, which only a Developer ID signature gives
		// (see scripts/codesign-macos.sh). It just ensures a clean
		// first-run experience for new items. Existing items keep whatever ACL
		// they had until the item is deleted and recreated (see pkg/cmd/auth).
		cfg.KeychainTrustApplication = true
		cfg.KeychainAccessibleWhenUnlocked = true
	}

	// LibSecretCollectionName only affects the Linux Secret Service backend;
	// the macOS and Windows backends ignore it. Left empty unless explicitly
	// overridden so 99designs/keyring falls back to ServiceName, preserving
	// existing behavior for all current users.
	if collection := os.Getenv(envKeyringCollection); collection != "" {
		cfg.LibSecretCollectionName = collection
	} else if collection := defaultKeyringCollection; collection != "" {
		cfg.LibSecretCollectionName = collection
	}

	settings := openOptions{}

	if envEnabled(os.Getenv(envAllowInsecure)) {
		settings.allowFile = true
	}
	if pass := strings.TrimSpace(os.Getenv(envPassphrase)); pass != "" {
		settings.passphrase = pass
	}
	if dir := strings.TrimSpace(os.Getenv(envFileDir)); dir != "" {
		settings.fileDir = dir
	}

	for _, opt := range opts {
		opt(&settings)
	}

	cfg.AllowedBackends = resolveAllowedBackends(settings)

	if usesFileBackend(cfg.AllowedBackends) {
		if err := configureFileBackend(&cfg, settings); err != nil {
			return keyring.Config{}, err
		}
	}

	return cfg, nil
}

// openKeyringWithTimeout opens the keyring with a timeout to prevent hangs
// when GUI-based keyrings try to show prompts in headless environments.
func openKeyringWithTimeout(cfg keyring.Config) (keyring.Keyring, error) {
	type result struct {
		kr  keyring.Keyring
		err error
	}

	ch := make(chan result, 1)
	go func() {
		kr, err := keyring.Open(cfg)
		ch <- result{kr, err}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), keyringTimeout())
	defer cancel()

	select {
	case res := <-ch:
		return res.kr, res.err
	case <-ctx.Done():
		return nil, ErrKeyringTimeout
	}
}

// Set writes a secret value.
func (s *Store) Set(key, value string) error {
	if s == nil || s.kr == nil {
		return errors.New("secret store not initialized")
	}

	return s.withTimeout(func() error {
		return s.setValue(key, value)
	})
}

// Get retrieves a secret value.
func (s *Store) Get(key string) (string, error) {
	if s == nil || s.kr == nil {
		return "", errors.New("secret store not initialized")
	}

	var value string
	err := s.withTimeout(func() error {
		var getErr error
		value, getErr = s.getValue(key)
		return getErr
	})
	if err != nil {
		if errors.Is(err, keyring.ErrKeyNotFound) {
			return "", os.ErrNotExist
		}
		return "", err
	}

	return value, nil
}

// Delete removes a stored secret. Missing items are treated as success.
func (s *Store) Delete(key string) error {
	if s == nil || s.kr == nil {
		return errors.New("secret store not initialized")
	}

	err := s.withTimeout(func() error {
		return s.deleteValue(key)
	})
	if err == nil || errors.Is(err, keyring.ErrKeyNotFound) || errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// withTimeout runs fn with a timeout to prevent keyring operations from hanging.
// The timeout includes the wait for the macOS Keychain lock.
func (s *Store) withTimeout(fn func() error) error {
	ch := make(chan error, 1)
	go func() {
		if s.fileStore {
			ch <- fn()
			return
		}
		ch <- withDarwinKeychainLock(fn)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), keyringTimeout())
	defer cancel()

	select {
	case err := <-ch:
		return err
	case <-ctx.Done():
		return fmt.Errorf("%w; %s", ErrKeyringTimeout, timeoutHint())
	}
}

// TokenKey returns the keyring identifier for a host token.
func TokenKey(hostKey string) string {
	return fmt.Sprintf("host/%s/token", hostKey)
}

// IsNoKeyringError reports whether the error indicates that no native keyring
// backend is available on the system.
func IsNoKeyringError(err error) bool {
	return errors.Is(err, keyring.ErrNoAvailImpl)
}

func resolveAllowedBackends(opts openOptions) []keyring.BackendType {
	if len(opts.allowedBackends) > 0 {
		return opts.allowedBackends
	}

	if backendEnv := strings.TrimSpace(os.Getenv(envBackend)); backendEnv != "" {
		return parseBackendList(backendEnv, opts.allowFile)
	}

	backends := defaultBackends()
	if opts.allowFile {
		backends = append(backends, keyring.FileBackend)
	}
	return backends
}

func defaultBackends() []keyring.BackendType {
	return defaultBackendsFor(runtime.GOOS, IsHeadless())
}

func defaultBackendsFor(goos string, headless bool) []keyring.BackendType {
	switch goos {
	case "darwin":
		return []keyring.BackendType{keyring.KeychainBackend}
	case "windows":
		// WinCred only. File is never a silent fallback — oversized OAuth
		// blobs are stored as multiple WinCred items (see chunk.go).
		return []keyring.BackendType{keyring.WinCredBackend}
	default:
		// In headless environments (SSH without X11, containers, etc.),
		// skip GUI-based backends that would hang waiting for unlock prompts.
		if headless {
			return []keyring.BackendType{
				keyring.KeyCtlBackend,
				keyring.PassBackend,
			}
		}
		return []keyring.BackendType{
			keyring.SecretServiceBackend,
			keyring.KWalletBackend,
			keyring.KeyCtlBackend,
			keyring.PassBackend,
		}
	}
}

func parseBackendList(raw string, allowFile bool) []keyring.BackendType {
	parts := strings.Split(raw, ",")
	var backends []keyring.BackendType
	for _, part := range parts {
		switch strings.TrimSpace(strings.ToLower(part)) {
		case "keychain":
			backends = append(backends, keyring.KeychainBackend)
		case "wincred":
			backends = append(backends, keyring.WinCredBackend)
		case "secret-service", "secretservice":
			backends = append(backends, keyring.SecretServiceBackend)
		case "kwallet":
			backends = append(backends, keyring.KWalletBackend)
		case "keyctl":
			backends = append(backends, keyring.KeyCtlBackend)
		case "pass":
			backends = append(backends, keyring.PassBackend)
		case "file":
			backends = append(backends, keyring.FileBackend)
		}
	}
	if !allowFile {
		filtered := backends[:0]
		for _, backend := range backends {
			if backend == keyring.FileBackend {
				continue
			}
			filtered = append(filtered, backend)
		}
		backends = filtered
	}
	return backends
}

func configureFileBackend(cfg *keyring.Config, opts openOptions) error {
	passphrase := opts.passphrase
	if passphrase == "" {
		if pwd := os.Getenv("KEYRING_FILE_PASSWORD"); pwd != "" {
			passphrase = pwd
		} else if pwd := os.Getenv("KEYRING_PASSWORD"); pwd != "" {
			passphrase = pwd
		}
	}

	switch {
	case passphrase != "":
		cfg.FilePasswordFunc = keyring.FixedStringPrompt(passphrase)
	case IsHeadless():
		return fmt.Errorf(
			"file backend requires a passphrase in headless environments; "+
				"set %s (or KEYRING_FILE_PASSWORD) or use %s to bypass the keyring entirely",
			envPassphrase, EnvToken,
		)
	default:
		cfg.FilePasswordFunc = keyring.TerminalPrompt
	}

	dir := opts.fileDir
	if dir == "" {
		if userDir, err := os.UserConfigDir(); err == nil {
			dir = filepath.Join(userDir, serviceName, "secrets")
		}
	}

	if dir != "" {
		cfg.FileDir = dir
	}
	return nil
}

func usesFileBackend(backends []keyring.BackendType) bool {
	for _, backend := range backends {
		if backend == keyring.FileBackend {
			return true
		}
	}
	return false
}

func envEnabled(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}
