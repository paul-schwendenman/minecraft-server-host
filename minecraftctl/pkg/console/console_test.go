package console

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

type fakeSender struct {
	sent    []string
	replies map[string]string
	errs    map[string]error
}

func (f *fakeSender) Send(c string) (string, error) {
	f.sent = append(f.sent, c)
	return f.replies[c], f.errs[c]
}
func (f *fakeSender) Close() error { return nil }

type scripted struct {
	lines   []string
	prompts []string
}

func (s *scripted) ReadLine(prompt string) (string, error) {
	s.prompts = append(s.prompts, prompt)
	if len(s.lines) == 0 {
		return "", io.EOF
	}
	l := s.lines[0]
	s.lines = s.lines[1:]
	return l, nil
}

func TestSessionSendsAndPrintsReplies(t *testing.T) {
	snd := &fakeSender{replies: map[string]string{
		"list":       "There are §e0§r of a max of 20 players online:\n",
		"say hi":     "",
		"time set 0": "Set the time to 0",
	}}
	in := &scripted{lines: []string{"list", "  ", "/say hi", " / time set 0 ", "///", ".help", ".exit", "never sent"}}
	var out bytes.Buffer
	if err := (&Session{Sender: snd, In: in, Out: &out}).Run(); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(snd.sent, "|"); got != "list|say hi|time set 0" {
		t.Errorf("sent %q", got)
	}
	want := "There are 0 of a max of 20 players online:\nSet the time to 0\n" + helpText
	if out.String() != want {
		t.Errorf("output %q, want %q", out.String(), want)
	}
}

func TestSessionStopNeedsConfirmation(t *testing.T) {
	for _, tc := range []struct {
		answer string
		sent   bool
	}{{"y", true}, {"YES", true}, {"n", false}, {"", false}} {
		snd := &fakeSender{}
		in := &scripted{lines: []string{"//stop", tc.answer}}
		var out bytes.Buffer
		s := &Session{Sender: snd, In: in, Out: &out, Confirm: ConfirmWith(in, &out)}
		if err := s.Run(); err != nil {
			t.Fatal(err)
		}
		if got := len(snd.sent) == 1; got != tc.sent {
			t.Errorf("answer %q: sent=%v, want %v", tc.answer, got, tc.sent)
		}
		if declined := out.String() == "Not stopping.\n"; declined == tc.sent {
			t.Errorf("answer %q: output %q", tc.answer, out.String())
		}
		if in.prompts[1] != confirmPrompt {
			t.Errorf("answer %q: second prompt %q", tc.answer, in.prompts[1])
		}
	}
}

// The server drops one leading slash itself, so no mix of slashes and
// whitespace may hide a stop from the confirmation.
func TestSessionStopHiddenBehindSlashes(t *testing.T) {
	for _, line := range []string{"//stop", "/ /stop", " / / stop", "\t/\t/stop", "/ / / StOp now"} {
		snd := &fakeSender{}
		in := &scripted{lines: []string{line, "n"}}
		s := &Session{Sender: snd, In: in, Out: io.Discard, Confirm: ConfirmWith(in, io.Discard)}
		if err := s.Run(); err != nil {
			t.Fatal(err)
		}
		if len(snd.sent) != 0 {
			t.Errorf("%q sent %q without confirmation", line, snd.sent)
		}
	}
	if got := normalize(" / /say  hi / there \r"); got != "say  hi / there" {
		t.Errorf("normalize = %q", got)
	}
}

func TestSessionStopWithoutConfirmFunc(t *testing.T) {
	snd := &fakeSender{}
	if err := (&Session{Sender: snd, In: &scripted{lines: []string{"STOP"}}, Out: io.Discard}).Run(); err != nil {
		t.Fatal(err)
	}
	if len(snd.sent) != 1 {
		t.Errorf("sent %v", snd.sent)
	}
}

func TestSessionErrors(t *testing.T) {
	snd := &fakeSender{errs: map[string]error{"bad": errors.New("boom"), "auth": ErrAuth}}
	var out bytes.Buffer
	err := (&Session{Sender: snd, In: &scripted{lines: []string{"bad", "auth", "after"}}, Out: &out}).Run()
	if !errors.Is(err, ErrAuth) {
		t.Errorf("err = %v, want ErrAuth", err)
	}
	if out.String() != "error: boom\n" || len(snd.sent) != 2 {
		t.Errorf("output %q, sent %v", out.String(), snd.sent)
	}
}

type fakeConn struct {
	fail   bool
	closed bool
}

func (c *fakeConn) Send(cmd string) (string, error) {
	if c.fail {
		return "", errors.New("connection reset")
	}
	return "ok " + cmd, nil
}
func (c *fakeConn) Close() error { c.closed = true; return nil }

func TestRconSenderReconnectsAfterFailure(t *testing.T) {
	var conns []*fakeConn
	s := &RconSender{dial: func() (rconConn, error) {
		c := &fakeConn{fail: len(conns) == 0}
		conns = append(conns, c)
		return c, nil
	}}
	if _, err := s.Send("a"); err == nil || !strings.Contains(err.Error(), "reconnect") {
		t.Fatalf("first send err = %v", err)
	}
	if !conns[0].closed {
		t.Error("broken connection not closed")
	}
	if r, err := s.Send("b"); err != nil || r != "ok b" {
		t.Fatalf("second send = %q, %v", r, err)
	}
	if len(conns) != 2 {
		t.Errorf("dialled %d times, want 2 (the failed command isn't resent)", len(conns))
	}
}

func TestTailLog(t *testing.T) {
	var gotArgs []string
	execCommand = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		gotArgs = append([]string{name}, args...)
		return exec.CommandContext(ctx, "printf", "line one\nline two\n")
	}
	t.Cleanup(func() { execCommand = exec.CommandContext })

	var out bytes.Buffer
	if err := TailLog(context.Background(), "minecraft@default.service", 5, &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != "line one\nline two\n" {
		t.Errorf("output %q", out.String())
	}
	if got := strings.Join(gotArgs, " "); got != "journalctl -u minecraft@default.service -f -o cat -n 5 --no-pager" {
		t.Errorf("ran %q", got)
	}
}

func TestTailLogLongLine(t *testing.T) {
	long := strings.Repeat("x", 2*1024*1024)
	execCommand = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		// A long line, then more output while the "journal" keeps running
		return exec.CommandContext(ctx, "sh", "-c", `head -c 2097152 /dev/zero | tr '\0' x; printf '\nafter\n'; exec sleep 30`)
	}
	t.Cleanup(func() { execCommand = exec.CommandContext })

	ctx, cancel := context.WithCancel(context.Background())
	var out lockedBuffer
	done := make(chan error, 1)
	go func() { done <- TailLog(ctx, "u", 5, &out) }()
	deadline := time.Now().Add(10 * time.Second)
	for !strings.HasSuffix(out.String(), "after\n") {
		select {
		case err := <-done:
			t.Fatalf("TailLog returned early: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			cancel()
			<-done
			t.Fatal("log stalled after a long line")
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Errorf("TailLog after cancel = %v", err)
	}
	if got := out.String(); got != long+"\nafter\n" {
		t.Errorf("output: %d bytes", len(got))
	}
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func TestHoldLockIsShared(t *testing.T) {
	path := filepath.Join(t.TempDir(), "console.lock")
	r1, err := HoldLock(path)
	if err != nil {
		t.Fatal(err)
	}
	r2, err := HoldLock(path)
	if err != nil {
		t.Fatalf("second console couldn't lock: %v", err)
	}

	// What autoshutdown does: an exclusive try must fail while any console is open.
	exclusive := func() bool {
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil
	}
	if exclusive() {
		t.Error("exclusive lock taken while consoles are open")
	}
	r1()
	if exclusive() {
		t.Error("exclusive lock taken while one console is still open")
	}
	r2()
	if !exclusive() {
		t.Error("exclusive lock refused after every console closed")
	}
}

func TestStripFormatting(t *testing.T) {
	if got := StripFormatting("§aGreen§r and §lbold"); got != "Green and bold" {
		t.Errorf("got %q", got)
	}
}
