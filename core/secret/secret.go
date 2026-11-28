// Package secret keeps API keys in the system keychain: the login
// Keychain on macOS, the Secret Service (GNOME Keyring, KWallet,
// KeePassXC) on Linux and the Credential Manager on Windows. Keys are
// stored under the service "rho" and an account name the config refers
// to (api_key_keyring).
package secret

import (
	"errors"
	"fmt"
	"strings"

	"github.com/zalando/go-keyring"
)

// Service is the keychain service Rho's keys are stored under.
const Service = "rho"

// ErrNotFound means no key is stored for the account.
var ErrNotFound = errors.New("no key stored in the system keychain")

// Get returns the key stored for account.
func Get(account string) (string, error) {
	if err := check(account); err != nil {
		return "", err
	}
	key, err := keyring.Get(Service, account)
	if err != nil {
		return "", wrap(account, err)
	}
	return key, nil
}

// Set stores key for account, replacing any stored key.
func Set(account, key string) error {
	if err := check(account); err != nil {
		return err
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return errors.New("the key is empty")
	}
	if err := keyring.Set(Service, account, key); err != nil {
		return wrap(account, err)
	}
	return nil
}

// Delete removes the key stored for account.
func Delete(account string) error {
	if err := check(account); err != nil {
		return err
	}
	if err := keyring.Delete(Service, account); err != nil {
		return wrap(account, err)
	}
	return nil
}

// Stored reports whether a key is stored for account. An unavailable
// keychain counts as no key.
func Stored(account string) bool {
	_, err := Get(account)
	return err == nil
}

// UseMemory replaces the system keychain with an empty in-memory store
// for the rest of the process. Tests use it so they never touch the
// real keychain.
func UseMemory() { keyring.MockInit() }

// UseFailing makes every keychain call fail with err, for testing how an
// unavailable keychain is reported.
func UseFailing(err error) { keyring.MockInitWithError(err) }

func check(account string) error {
	if strings.TrimSpace(account) == "" {
		return errors.New("no keychain account given")
	}
	return nil
}

func wrap(account string, err error) error {
	if errors.Is(err, keyring.ErrNotFound) {
		return fmt.Errorf("%w for %q", ErrNotFound, account)
	}
	return fmt.Errorf("system keychain (account %q): %w", account, err)
}
