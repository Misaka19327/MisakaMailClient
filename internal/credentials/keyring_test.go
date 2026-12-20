package credentials

import (
	"os"
	"strings"
	"testing"
)

// TestRoundTrip stores and retrieves a password through the OS credential
// store, then removes it. This exercises the real keyring backend on the host.
func TestRoundTrip(t *testing.T) {
	const email = "misaka-mail-test@example.com"
	const secret = "super-secret-authorization-code-123"

	t.Cleanup(func() { _ = DeletePassword(email) })

	if err := SetPassword(email, secret); err != nil {
		t.Fatalf("SetPassword: %v", err)
	}
	got, err := GetPassword(email)
	if err != nil {
		t.Fatalf("GetPassword: %v", err)
	}
	if got != secret {
		t.Errorf("GetPassword: got %q want %q", got, secret)
	}
	if err := DeletePassword(email); err != nil {
		t.Fatalf("DeletePassword: %v", err)
	}
	if _, err := GetPassword(email); err == nil {
		t.Error("GetPassword after delete: expected error, got nil")
	}
}

// TestFileBackendRoundTrip verifies the headless encrypted file keyring backend
// persists encrypted items to EnvKeyringDir when EnvKeyringPassword is set.
func TestFileBackendRoundTrip(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(EnvKeyringPassword, "test-master-passphrase-for-ci")
	t.Setenv(EnvKeyringDir, dir)

	const email = "headless-test@example.com"
	const secret = "super-secret-headless-auth-code-456"

	if err := SetPassword(email, secret); err != nil {
		t.Fatalf("SetPassword (file): %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) == 0 {
		t.Fatalf("expected encrypted keyring file in %s, found none", dir)
	}
	for _, e := range entries {
		raw, err := os.ReadFile(dir + string(os.PathSeparator) + e.Name())
		if err != nil {
			t.Fatalf("ReadFile %s: %v", e.Name(), err)
		}
		if strings.Contains(string(raw), secret) {
			t.Fatalf("keyring file %s leaked plaintext secret", e.Name())
		}
	}

	got, err := GetPassword(email)
	if err != nil {
		t.Fatalf("GetPassword (file): %v", err)
	}
	if got != secret {
		t.Errorf("GetPassword (file): got %q want %q", got, secret)
	}
	if err := DeletePassword(email); err != nil {
		t.Fatalf("DeletePassword (file): %v", err)
	}
	if _, err := GetPassword(email); err == nil {
		t.Error("GetPassword (file) after delete: expected error, got nil")
	}
}
