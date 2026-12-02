//go:build !windows

package tools

import "testing"

func TestUserShell(t *testing.T) {
	tests := []struct{ name, env, want string }{
		{"SHELL set", "/usr/local/bin/fish", "/usr/local/bin/fish"},
		{"SHELL unset", "", fallbackShell},
		{"SHELL blank", "  ", fallbackShell},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("SHELL", tt.env)
			got, err := UserShell("/ignored/bash")
			if err != nil || got != tt.want {
				t.Errorf("UserShell = %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}
