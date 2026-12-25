//go:build darwin

package secret

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// The timeout message sent the user to the encrypted file store, but that store
// waited for the same lock as the Keychain.
func TestFileStoreFromTimeoutHintIgnoresKeychainLock(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SSH_TTY", "/dev/ttys000")
	t.Setenv(envTimeout, "2s")
	lockPath, err := darwinKeychainLockPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		t.Fatal(err)
	}
	held, err := os.Create(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Close() }()
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}

	for name, value := range map[string]string{envBackend: "file", envAllowInsecure: "1"} {
		if hint := timeoutHint(); !strings.Contains(hint, name+"="+value) {
			t.Errorf("hint %q does not name %s=%s", hint, name, value)
		}
		t.Setenv(name, value)
	}
	store, err := Open(WithPassphrase("test-pass"), WithFileDir(filepath.Join(t.TempDir(), "secrets")))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Set(TokenKey("test"), "value"); err != nil {
		t.Errorf("the file store waits for the Keychain lock: %v", err)
	}
}
