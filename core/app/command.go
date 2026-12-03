package app

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/NDari/rho/core/events"
	"github.com/NDari/rho/core/provider"
	"github.com/NDari/rho/core/tools"
)

// CommandOutput is a command line the user ran with "! " and its output,
// which is attached to the next message they send.
type CommandOutput struct {
	Line string `json:"line"`
	// ExitCode is -1 when the command did not exit by itself (cancelled,
	// timed out, or it could not start).
	ExitCode int `json:"exit_code"`
	// Text is what the model gets: the output, cut as for the bash tool,
	// and a status line.
	Text    string `json:"text"`
	IsError bool   `json:"is_error,omitempty"`
	// Cancelled reports a command stopped by the user; it is not attached.
	Cancelled bool `json:"cancelled,omitempty"`
	// Display is the frontends' view of the output.
	Display *events.Display `json:"display,omitempty"`
}

// RunCommandLine runs a line the user typed after "! " in their own shell
// (tools.UserShell), in the working directory, as the bash tool runs its
// commands: no stdin, bash.timeout, output streamed to progress and cut
// for the model. The shell gets RHO_SHELL=1, as /shell does.
func (a *App) RunCommandLine(ctx context.Context, line string, progress func(string)) CommandOutput {
	out := CommandOutput{Line: line, ExitCode: -1}
	shell, err := tools.UserShell(a.Config.Bash.Shell)
	if err != nil {
		out.Text, out.IsError = err.Error(), true
		return out
	}
	timeout := a.Config.Bash.Timeout
	if timeout <= 0 {
		timeout = 120
	}
	r := tools.RunCommand(ctx, tools.Command{
		Shell:   shell,
		Dir:     a.Paths.Cwd,
		Line:    line,
		Timeout: timeout,
		Env:     []string{"RHO_SHELL=1"},
	}, progress)
	for _, b := range r.Content {
		if b.Type == provider.BlockText {
			out.Text += b.Text
		}
	}
	out.IsError = r.IsError
	out.Display = r.Display
	if r.Display != nil && r.Display.ExitCode != nil {
		out.ExitCode = *r.Display.ExitCode
	}
	out.Cancelled = ctx.Err() != nil
	return out
}

// commandPrefix starts the text block of an attached command.
const commandPrefix = provider.CommandTag

// Block is the text block the command is attached as: its line and exit
// code in a <command> tag around the output, as @file contents are
// attached in a <file> tag.
func (c CommandOutput) Block() provider.Block {
	return provider.Text(fmt.Sprintf("%s%q exit=\"%d\">\n%s\n</command>", commandPrefix, c.Line, c.ExitCode, strings.TrimRight(c.Text, "\n")))
}

// parseCommandBlock reads a block written by CommandOutput.Block.
func parseCommandBlock(s string) (CommandOutput, bool) {
	rest, ok := strings.CutPrefix(s, commandPrefix)
	if !ok {
		return CommandOutput{}, false
	}
	q, err := strconv.QuotedPrefix(rest)
	if err != nil {
		return CommandOutput{}, false
	}
	line, err := strconv.Unquote(q)
	if err != nil {
		return CommandOutput{}, false
	}
	header, body, _ := strings.Cut(rest[len(q):], "\n")
	c := CommandOutput{Line: line, ExitCode: -1}
	if _, err := fmt.Sscanf(header, ` exit="%d">`, &c.ExitCode); err != nil {
		return CommandOutput{}, false
	}
	c.Text = strings.TrimSuffix(strings.TrimSuffix(body, "</command>"), "\n")
	c.IsError = c.ExitCode != 0
	// The card shows the output without the status line after it.
	text := c.Text
	if i := strings.LastIndexByte(text, '\n'); i >= 0 {
		text = text[:i+1]
	} else {
		text = ""
	}
	code := c.ExitCode
	c.Display = &events.Display{Kind: "text", Text: text, ExitCode: &code}
	return c, true
}

// AttachCommands adds the output of commands to a user message, after
// its text. A message with no text then holds only the attachments.
func AttachCommands(msg provider.Message, cmds []CommandOutput) provider.Message {
	if len(cmds) == 0 {
		return msg
	}
	if len(msg.Content) > 0 && msg.Content[0].Type == provider.BlockText && msg.Content[0].Text == "" {
		msg.Content = msg.Content[1:]
	}
	for _, c := range cmds {
		msg.Content = append(msg.Content, c.Block())
	}
	return msg
}

// CommandBlocks returns the blocks AttachCommands would add.
func CommandBlocks(cmds []CommandOutput) []provider.Block {
	var out []provider.Block
	for _, c := range cmds {
		out = append(out, c.Block())
	}
	return out
}
