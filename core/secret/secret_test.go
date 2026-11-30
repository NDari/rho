package secret

import (
	"errors"
	"strings"
	"testing"
)

func TestStoreGetDelete(t *testing.T) {
	UseMemory()
	if _, err := Get("openrouter"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get before Set: err = %v, want ErrNotFound", err)
	}
	if Stored("openrouter") {
		t.Fatal("Stored before Set")
	}
	if err := Set("openrouter", "  sk-test\n"); err != nil {
		t.Fatal(err)
	}
	if got, err := Get("openrouter"); err != nil || got != "sk-test" {
		t.Fatalf("Get = %q, %v; want the trimmed key", got, err)
	}
	if !Stored("openrouter") {
		t.Fatal("not Stored after Set")
	}
	if err := Delete("openrouter"); err != nil {
		t.Fatal(err)
	}
	if err := Delete("openrouter"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second Delete: err = %v, want ErrNotFound", err)
	}
}

func TestInvalidInput(t *testing.T) {
	UseMemory()
	tests := []struct {
		name string
		err  error
	}{
		{"get without account", func() error { _, err := Get(" "); return err }()},
		{"set without account", Set("", "sk-test")},
		{"set empty key", Set("openrouter", " \n")},
		{"delete without account", Delete("")},
	}
	for _, tt := range tests {
		if tt.err == nil {
			t.Errorf("%s: no error", tt.name)
		}
	}
}

func TestUnavailable(t *testing.T) {
	UseFailing(errors.New("no session bus"))
	defer UseMemory()
	_, err := Get("openrouter")
	if err == nil || errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "no session bus") {
		t.Fatalf("err = %v, want the keychain's error", err)
	}
	if Stored("openrouter") {
		t.Fatal("Stored with an unavailable keychain")
	}
}

// TestErrorsDoNotShowTheKey checks that a failing keychain's errors name
// the account but never the key.
func TestErrorsDoNotShowTheKey(t *testing.T) {
	UseFailing(errors.New("no session bus"))
	defer UseMemory()
	err := Set("openrouter", "sk-secret-value")
	want := `system keychain (account "openrouter"): no session bus`
	if err == nil || err.Error() != want {
		t.Errorf("Set: err = %v, want %s", err, want)
	}
}
