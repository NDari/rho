package tui

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"runtime"
	"sync/atomic"

	tea "charm.land/bubbletea/v2"
)

// shellDoneMsg reports that the /shell shell exited.
type shellDoneMsg struct{ err error }

// shellCmd runs the /shell shell in place of the TUI and records its
// process while it runs, so that a signal that quits Rho can hang it up.
type shellCmd struct {
	*exec.Cmd
	running *atomic.Pointer[os.Process]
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
	defer c.running.Store(nil)
	return c.Wait()
}

// openShell suspends the TUI while an interactive shell runs in the
// working directory.
func (m *Model) openShell() tea.Cmd {
	c, err := m.shellCommand()
	if err != nil {
		m.setFlash("shell: " + err.Error())
		return nil
	}
	return tea.Exec(c, func(err error) tea.Msg { return shellDoneMsg{err: err} })
}

// shellCommand returns the /shell shell. RHO_SHELL=1 tells it (and the
// user's prompt) that it runs inside Rho.
func (m *Model) shellCommand() (*shellCmd, error) {
	path, err := shellPath(m.app.Config.Bash.Shell)
	if err != nil {
		return nil, err
	}
	c := exec.Command(path, shellArgs...)
	c.Dir = m.app.Paths.Cwd
	c.Env = append(os.Environ(), "RHO_SHELL=1")
	setDeathSignal(c)
	return &shellCmd{Cmd: c, running: &m.shell}, nil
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
