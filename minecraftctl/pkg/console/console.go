// Package console is the interactive server console behind
// `minecraftctl console`: a prompt that sends each line to the server and
// prints the reply, with the server's log alongside it when run on the
// instance.
package console

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// Sender delivers one console command to the server. Send returns the
// server's reply, which may be empty (and always is for transports that
// can't answer, like the stdin FIFO planned in docs/plans/server-console.md).
type Sender interface {
	Send(command string) (string, error)
	Close() error
}

// LineReader reads one line of input after showing prompt. It returns io.EOF
// when the user leaves (Ctrl-D, or Ctrl-C on a terminal).
type LineReader interface {
	ReadLine(prompt string) (string, error)
}

const (
	Prompt        = "> "
	confirmPrompt = "Stop the server? Everyone online is disconnected. [y/N] "
)

// Session runs the read-send-print loop.
type Session struct {
	Sender Sender
	In     LineReader
	Out    io.Writer
	// Confirm reports whether `stop` may be sent, and says why not when it
	// may not. nil sends it without asking.
	Confirm func() bool
}

const helpText = `Lines are sent to the server as commands (a leading "/" is optional).
  .help         show this help
  .exit, .quit  leave the console (also Ctrl-D)
"stop" asks for confirmation first.
`

// Run reads lines until EOF or .exit. A failed command is reported and the
// loop carries on, except for an authentication failure, which no retry
// can fix.
func (s *Session) Run() error {
	for {
		line, err := s.In.ReadLine(Prompt)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		command := normalize(line)
		switch command {
		case "":
			continue
		case ".exit", ".quit":
			return nil
		case ".help":
			fmt.Fprint(s.Out, helpText)
			continue
		}
		if isStop(command) && s.Confirm != nil && !s.Confirm() {
			continue
		}
		reply, err := s.Sender.Send(command)
		if err != nil {
			if errors.Is(err, ErrAuth) {
				return err
			}
			fmt.Fprintf(s.Out, "error: %v\n", err)
			continue
		}
		if reply = strings.TrimRight(StripFormatting(reply), "\n"); reply != "" {
			fmt.Fprintln(s.Out, reply)
		}
	}
}

// ConfirmWith asks the confirmation question on in and reports whether the
// answer was yes. Leaving (EOF) counts as no.
func ConfirmWith(in LineReader, out io.Writer) func() bool {
	return func() bool {
		answer, err := in.ReadLine(confirmPrompt)
		a := strings.ToLower(strings.TrimSpace(answer))
		if err == nil && (a == "y" || a == "yes") {
			return true
		}
		fmt.Fprintln(out, "Not stopping.")
		return false
	}
}

// normalize trims a line and drops the leading slash players are used to
// typing in chat; the server console takes commands without it. Leading
// slashes and whitespace go together, in any mix: the server strips a slash
// itself, so "//stop" or "/ /stop" would otherwise reach it as "/stop" and
// stop it without isStop noticing.
func normalize(line string) string {
	return strings.TrimRight(strings.TrimLeft(line, "/ \t"), " \t\r\n")
}

func isStop(command string) bool {
	return strings.EqualFold(strings.Fields(command)[0], "stop")
}

var formatCode = regexp.MustCompile("§.")

// StripFormatting removes Minecraft's § formatting codes, which some replies
// carry and a terminal would show as noise.
func StripFormatting(s string) string {
	return formatCode.ReplaceAllString(s, "")
}
