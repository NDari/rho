package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/NDari/rho/core/secret"
)

func TestKeyCmd(t *testing.T) {
	secret.UseMemory()
	run := func(stdin string, args ...string) (string, error) {
		var out bytes.Buffer
		cmd := newRootCmd()
		cmd.SetArgs(args)
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetIn(strings.NewReader(stdin))
		err := cmd.Execute()
		return out.String(), err
	}

	if out, err := run("sk-test\n", "key", "set", "openrouter"); err != nil || !strings.Contains(out, `"api_key_keyring": "openrouter"`) {
		t.Fatalf("set: %q, %v", out, err)
	}
	if got, err := secret.Get("openrouter"); err != nil || got != "sk-test" {
		t.Fatalf("stored key = %q, %v", got, err)
	}
	if _, err := run("\n", "key", "set", "openrouter"); err == nil {
		t.Error("set with an empty key: no error")
	}
	if got, _ := secret.Get("openrouter"); got != "sk-test" {
		t.Errorf("an empty key replaced the stored one: %q", got)
	}
	if _, err := run("", "key", "rm", "openrouter"); err != nil {
		t.Fatalf("rm: %v", err)
	}
	if secret.Stored("openrouter") {
		t.Error("key still stored after rm")
	}
	if _, err := run("", "key", "rm", "openrouter"); err == nil || !strings.Contains(err.Error(), "no key stored") {
		t.Errorf("rm of a missing key: err = %v", err)
	}
}
