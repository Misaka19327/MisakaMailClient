// Package credentials stores account passwords in the OS credential store.
//
// On Windows this is the Credential Manager (wincred backend); on macOS the
// Keychain; on Linux the Secret Service / KWallet / keyctl. The password is
// never written to disk in plaintext. The backend is pinned to the OS-native
// store to avoid falling back to the passphrase-protected file backend, which
// would prompt the user for a master password.
package credentials

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/99designs/keyring"
)

const serviceName = "misaka-mail"

// EnvKeyringPassword enables the encrypted file keyring backend for headless
// or containerized environments without an OS-native keyring daemon.
const EnvKeyringPassword = "MISAKA_MAIL_KEYRING_PASSWORD"

// EnvKeyringDir optionally overrides the directory used by the encrypted file
// keyring backend (defaults to <UserConfigDir>/misaka-mail/keyring).
const EnvKeyringDir = "MISAKA_MAIL_KEYRING_DIR"

func open() (keyring.Keyring, error) {
	cfg := keyring.Config{ServiceName: serviceName}
	if pass := os.Getenv(EnvKeyringPassword); pass != "" {
		dir := os.Getenv(EnvKeyringDir)
		if dir == "" {
			base, err := os.UserConfigDir()
			if err != nil {
				return nil, fmt.Errorf("resolve config dir for file keyring: %w", err)
			}
			dir = filepath.Join(base, serviceName, "keyring")
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("create file keyring dir: %w", err)
		}
		cfg.AllowedBackends = []keyring.BackendType{keyring.FileBackend}
		cfg.FileDir = dir
		cfg.FilePasswordFunc = func(_ string) (string, error) {
			return pass, nil
		}
		kr, err := keyring.Open(cfg)
		if err != nil {
			return nil, fmt.Errorf("open file credential store: %w", err)
		}
		return kr, nil
	}
	// Pin the backend to the OS-native store.
	switch runtime.GOOS {
	case "windows":
		cfg.AllowedBackends = []keyring.BackendType{keyring.WinCredBackend}
	case "darwin":
		cfg.AllowedBackends = []keyring.BackendType{keyring.KeychainBackend}
	case "linux":
		cfg.AllowedBackends = []keyring.BackendType{keyring.SecretServiceBackend, keyring.KWalletBackend, keyring.KeyCtlBackend}
	}
	kr, err := keyring.Open(cfg)
	if err != nil {
		return nil, fmt.Errorf("open credential store: %w", err)
	}
	return kr, nil
}

// SetPassword stores the password for the given account email.
func SetPassword(email, password string) error {
	kr, err := open()
	if err != nil {
		return err
	}
	return kr.Set(keyring.Item{
		Key:   email,
		Data:  []byte(password),
		Label: "misaka-mail: " + email,
	})
}

// GetPassword retrieves the password for the given account email.
func GetPassword(email string) (string, error) {
	kr, err := open()
	if err != nil {
		return "", err
	}
	item, err := kr.Get(email)
	if err != nil {
		return "", err
	}
	return string(item.Data), nil
}

// DeletePassword removes the stored password for the given account email. A
// missing entry is not an error.
func DeletePassword(email string) error {
	kr, err := open()
	if err != nil {
		return err
	}
	if err := kr.Remove(email); err != nil && err != keyring.ErrKeyNotFound {
		return err
	}
	return nil
}
