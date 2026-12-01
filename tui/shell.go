package tui

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"sync/atomic"

	tea "charm.land/bubbletea/v2"
	"golang.org/x/term"

	"github.com/NDari/rho/core/config"
	"github.com/NDari/rho/core/prompt"
)

// shellDoneMsg reports that the /shell shell exited.
type shellDoneMsg struct{ err error }

// shellCmd runs the /shell shell, or a command, in place of the TUI and
// records its process while it runs, so that a signal that quits Rho can
// hang it up.
type shellCmd struct {
	*exec.Cmd
	running *atomic.Pointer[os.Process]
	// pause waits for a key after the command exits.
	pause bool
}

func (c *shellCmd) SetStdin(r io.Reader)  { c.Stdin = r }
func (c *shellCmd) SetStdout(w io.Writer) { c.Stdout = w }
func (c *shellCmd) SetStderr(w io.Writer) { c.Stderr = w }

func (c *shellCmd) Run() error {
	// On Linux the death signal is sent when the thread that started the
	// shell exits, not the process, so keep this goroutine on its thread
	// until the shell is done.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := c.Start(); err != nil {
		return err
	}
	c.running.Store(c.Process)
	err := c.Wait()
	c.running.Store(nil)
	if c.pause {
		waitForKey(c.Stdin, c.Stdout)
	}
	return err
}

// waitForKey asks for a key and waits for it, so that the output of a
// command can be read before the TUI comes back. It does nothing when in
// is not a terminal.
func waitForKey(in io.Reader, out io.Writer) {
	f, ok := in.(interface{ Fd() uintptr })
	if !ok || !term.IsTerminal(int(f.Fd())) {
		return
	}
	fd := int(f.Fd())
	_, _ = fmt.Fprint(out, "\r\n[Press any key to return to Rho]")
	state, err := term.MakeRaw(fd)
	if err != nil {
		return
	}
	defer func() { _ = term.Restore(fd, state) }()
	// One read takes a whole key, including the escape sequence of an
	// arrow or function key.
	buf := make([]byte, 64)
	_, _ = in.Read(buf)
}

// runInTerminal suspends the TUI while line runs in the user's shell, or
// an interactive shell when line is empty.
func (m *Model) runInTerminal(line string, pause bool) tea.Cmd {
	c, err := m.shellCommand(line, pause)
	if err != nil {
		m.setFlash("shell: " + err.Error())
		return nil
	}
	return tea.Exec(c, func(err error) tea.Msg { return shellDoneMsg{err: err} })
}

// shellCommand returns the user's shell running line (with -c), or an
// interactive shell when line is empty. RHO_SHELL=1 tells it (and the
// user's prompt) that it runs inside Rho.
func (m *Model) shellCommand(line string, pause bool) (*shellCmd, error) {
	path, err := shellPath(m.app.Config.Bash.Shell)
	if err != nil {
		return nil, err
	}
	args := shellArgs
	if line != "" {
		args = []string{"-c", line}
	}
	c := exec.Command(path, args...)
	c.Dir = m.app.Paths.Cwd
	c.Env = append(os.Environ(), "RHO_SHELL=1")
	setDeathSignal(c)
	return &shellCmd{Cmd: c, running: &m.shell, pause: pause}, nil
}

// userCommands returns the commands of tui.commands that can run, and
// warnings for those that can't.
func userCommands(cmds map[string]config.Command) (map[string]config.Command, []string) {
	builtin := map[string]bool{}
	for _, c := range builtinCommands {
		builtin[c.name] = true
	}
	names := make([]string, 0, len(cmds))
	for n := range cmds {
		names = append(names, n)
	}
	sort.Strings(names)
	out := map[string]config.Command{}
	var warnings []string
	for _, n := range names {
		c := cmds[n]
		switch {
		case n == "" || strings.ContainsAny(n, " \t/"):
			warnings = append(warnings, fmt.Sprintf("tui.commands: %q is not a valid command name (no spaces or slashes); ignored", n))
		case builtin[n]:
			warnings = append(warnings, fmt.Sprintf("tui.commands: /%s is a built-in command; ignored", n))
		case strings.TrimSpace(c.Run) == "":
			warnings = append(warnings, fmt.Sprintf("tui.commands: /%s has no run command; ignored", n))
		default:
			out[n] = c
		}
	}
	return out, warnings
}

// commandLine returns the command line for a user command: the arguments,
// as typed, replace $ARGS, $1… and ${1}…, or go at the end when it has
// none of them.
func commandLine(run, args string) string {
	args = strings.TrimSpace(args)
	line, used := prompt.SubstituteArgs(run, args, splitTyped(args))
	if !used && args != "" {
		line += " " + args
	}
	return line
}

// splitTyped splits s at whitespace outside quotes and keeps the quotes,
// so that each argument reaches the shell as it was typed.
func splitTyped(s string) []string {
	var out []string
	var cur strings.Builder
	var quote rune
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '"' || r == '\'':
			quote = r
		case r == ' ' || r == '\t' || r == '\n':
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
			continue
		}
		cur.WriteRune(r)
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// finishShell reports a shell that could not start. The exit status of a
// shell that ran is that of its last command, so it is not an error.
func (m *Model) finishShell(msg shellDoneMsg) {
	m.dirty = true
	var exit *exec.ExitError
	if msg.err != nil && !errors.As(msg.err, &exit) {
		m.setFlash("shell: " + msg.err.Error())
	}
}

// hangUpShell ends the /shell shell, if one is running.
func (m *Model) hangUpShell() {
	if p := m.shell.Load(); p != nil {
		hangUp(p)
	}
}
