package main

import (
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/NDari/rho/core/secret"
)

// maxKey is the most key text read from stdin.
const maxKey = 64 << 10

func newKeyCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "key",
		Short: "Store API keys in the system keychain",
		Long: "Store API keys in the system keychain (the login Keychain on macOS, the Secret Service on Linux, the Credential Manager on Windows).\n" +
			`A provider uses the key stored under ACCOUNT when its config sets "api_key_keyring": "ACCOUNT" and its api_key_env variable is not set.`,
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "set <account>",
		Short: "Store a key, read from the terminal without echo or from stdin",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			key, err := readKey(cmd, args[0])
			if err != nil {
				return err
			}
			if err := secret.Set(args[0], key); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Stored the key for %q. Providers with \"api_key_keyring\": %q use it.\n", args[0], args[0])
			return nil
		},
	}, &cobra.Command{
		Use:   "rm <account>",
		Short: "Remove a stored key",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := secret.Delete(args[0]); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Removed the key for %q.\n", args[0])
			return nil
		},
	})
	return cmd
}

// readKey reads a key from the terminal without echoing it, or from
// whatever is piped into stdin.
func readKey(cmd *cobra.Command, account string) (string, error) {
	in := cmd.InOrStdin()
	if f, ok := in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		fmt.Fprintf(cmd.ErrOrStderr(), "API key for %s: ", account)
		b, err := term.ReadPassword(int(f.Fd()))
		fmt.Fprintln(cmd.ErrOrStderr())
		if err != nil {
			return "", fmt.Errorf("read the key: %w", err)
		}
		return string(b), nil
	}
	b, err := io.ReadAll(io.LimitReader(in, maxKey))
	if err != nil {
		return "", fmt.Errorf("read the key: %w", err)
	}
	return string(b), nil
}
