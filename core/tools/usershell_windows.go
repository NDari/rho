package tools

// UserShell returns Git Bash, found as the bash tool finds it (override is
// bash.shell). $SHELL is not used: Git Bash sets it to a path such as
// /usr/bin/bash, which Windows cannot run.
func UserShell(override string) (string, error) { return findShell(override) }
