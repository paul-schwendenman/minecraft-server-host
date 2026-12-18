package console

import (
	"bufio"
	"io"
	"sync"

	"golang.org/x/term"
)

// TermInput reads lines from a terminal in raw mode, with line editing and
// history. Writes to it from any goroutine (log lines arriving while the user
// types) are printed above the prompt, which is then redrawn.
type TermInput struct {
	t *term.Terminal
}

// NewTermInput wraps a terminal already put in raw mode (term.MakeRaw).
func NewTermInput(rw io.ReadWriter) *TermInput {
	return &TermInput{t: term.NewTerminal(rw, Prompt)}
}

func (in *TermInput) ReadLine(prompt string) (string, error) {
	in.t.SetPrompt(prompt)
	return in.t.ReadLine()
}

// Write prints above the prompt; Terminal translates \n to \r\n.
func (in *TermInput) Write(p []byte) (int, error) {
	return in.t.Write(p)
}

// PlainInput reads lines without a terminal (piped input). It shows no
// prompt, so piped output holds only what the server said.
type PlainInput struct {
	sc *bufio.Scanner
}

func NewPlainInput(r io.Reader) *PlainInput {
	return &PlainInput{sc: bufio.NewScanner(r)}
}

func (in *PlainInput) ReadLine(string) (string, error) {
	if in.sc.Scan() {
		return in.sc.Text(), nil
	}
	if err := in.sc.Err(); err != nil {
		return "", err
	}
	return "", io.EOF
}

// SyncWriter serialises writes from the log tail and the session.
type SyncWriter struct {
	mu sync.Mutex
	W  io.Writer
}

func (w *SyncWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.W.Write(p)
}
