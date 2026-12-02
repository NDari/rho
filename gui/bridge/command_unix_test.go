//go:build !windows

package bridge

import (
	"strings"
	"testing"
	"time"

	"github.com/NDari/rho/core/app"
	"github.com/NDari/rho/core/provider"
	"github.com/NDari/rho/core/provider/fake"
)

func TestRunCommandLineAndSendWith(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	var sent provider.Message
	b, h := newTestBridge(t, fake.Step{Text: "ok", Check: func(r provider.Request) { sent = r.Messages[len(r.Messages)-1] }})
	out, err := b.RunCommandLine("c1", "echo hi; exit 2")
	if err != nil || out.ExitCode != 2 || !strings.Contains(out.Text, "hi\nExit code: 2") {
		t.Fatalf("out = %+v, %v", out, err)
	}
	evs := h.waitFor(t, "tool_output")
	if o := lastEvent(t, evs, "tool_output"); o["id"] != "c1" || !strings.Contains(o["text"].(string), "hi") {
		t.Errorf("tool_output = %v", o)
	}

	if err := b.SendWith("why", false, []app.CommandOutput{out}); err != nil {
		t.Fatal(err)
	}
	h.waitFor(t, "turn_end")
	p := app.UserMessageParts(sent)
	if p.Text != "why" || len(p.Commands) != 1 || p.Commands[0].Line != "echo hi; exit 2" {
		t.Errorf("sent %+v", p)
	}
	if tr := b.Transcript(); len(tr.Items) == 0 || len(tr.Items[0].Commands) != 1 {
		t.Errorf("transcript = %+v", tr.Items)
	}
}

func TestStopCommand(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	b, _ := newTestBridge(t)
	done := make(chan app.CommandOutput, 1)
	go func() {
		out, _ := b.RunCommandLine("c1", "sleep 10")
		done <- out
	}()
	time.Sleep(100 * time.Millisecond)
	if _, err := b.RunCommandLine("c2", "true"); err == nil {
		t.Error("a second line ran while one was running")
	}
	b.StopCommand()
	select {
	case out := <-done:
		if !out.Cancelled {
			t.Errorf("out = %+v", out)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("StopCommand did not stop the command")
	}
}

func TestTakeQueuedKeepsCommands(t *testing.T) {
	b, h := newTestBridge(t, fake.Step{Wait: true})
	if err := b.Send("start", false); err != nil {
		t.Fatal(err)
	}
	h.waitFor(t, "turn_start")
	cmd := app.CommandOutput{Line: "ls", Text: "a\nExit code: 0"}
	if err := b.SendWith("look", false, []app.CommandOutput{cmd}); err != nil {
		t.Fatal(err)
	}
	q := b.TakeQueued()
	if len(q) != 1 || q[0].Text != "look" || len(q[0].Commands) != 1 || q[0].Commands[0].Line != "ls" {
		t.Errorf("TakeQueued = %+v", q)
	}
	b.Cancel()
}
