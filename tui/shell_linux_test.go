package tui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestShellDiesWithRho kills a process running /shell with SIGKILL, so
// it cannot clean up, and checks that the kernel hangs up the shell.
func TestShellDiesWithRho(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	helper := exec.Command(os.Args[0], "-test.run=^TestShellDeathHelper$")
	helper.Env = append(os.Environ(), "RHO_TEST_SHELL_PIDFILE="+pidFile)
	if err := helper.Start(); err != nil {
		t.Fatal(err)
	}
	var pid int
	for deadline := time.Now().Add(10 * time.Second); pid == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			_ = helper.Process.Kill()
			t.Fatal("shell did not start")
		}
		data, _ := os.ReadFile(pidFile)
		pid, _ = strconv.Atoi(strings.TrimSpace(string(data)))
	}
	_ = helper.Process.Kill()
	_ = helper.Wait()
	for deadline := time.Now().Add(5 * time.Second); alive(pid); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatal("shell still running after Rho was killed")
		}
	}
}

// alive reports whether pid runs. A zombie (dead, not yet reaped by its
// new parent) does not count.
func alive(pid int) bool {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	// The state follows the command name, which is in parentheses.
	s := string(data)
	i := strings.LastIndexByte(s, ')')
	return i < 0 || i+2 >= len(s) || s[i+2] != 'Z'
}

// TestShellDeathHelper is the Rho that TestShellDiesWithRho kills: it runs
// a shell that writes its process ID and waits.
func TestShellDeathHelper(t *testing.T) {
	pidFile := os.Getenv("RHO_TEST_SHELL_PIDFILE")
	if pidFile == "" {
		t.Skip("run by TestShellDiesWithRho")
	}
	t.Setenv("SHELL", fakeShell(t, "echo $$ > "+pidFile+"\nexec sleep 60\n"))
	m := newEditorModel(t)
	c, err := m.shellCommand("", false)
	if err != nil {
		t.Fatal(err)
	}
	_ = c.Run()
}
