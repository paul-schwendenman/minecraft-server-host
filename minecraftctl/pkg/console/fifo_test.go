package console

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func makeFIFO(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "world.stdin")
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

// readFIFO holds the FIFO open for reading, like systemd does, and returns
// a scanner over what's written to it.
func readFIFO(t *testing.T, path string) *bufio.Scanner {
	t.Helper()
	// O_RDWR so the open doesn't wait for a writer, and reads never see EOF
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return bufio.NewScanner(f)
}

func TestFIFOSenderWritesLines(t *testing.T) {
	path := makeFIFO(t)
	sc := readFIFO(t, path)
	s := &FIFOSender{Path: path}
	if err := s.Check(); err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"say hi", "list"} {
		if r, err := s.Send(c); err != nil || r != "" {
			t.Fatalf("Send(%q) = %q, %v", c, r, err)
		}
	}
	for _, want := range []string{"say hi", "list"} {
		if !sc.Scan() || sc.Text() != want {
			t.Errorf("read %q, want %q", sc.Text(), want)
		}
	}
}

func TestFIFOSenderErrors(t *testing.T) {
	noReader := makeFIFO(t)
	if err := (&FIFOSender{Path: noReader}).Check(); err == nil || !strings.Contains(err.Error(), "nothing is reading") {
		t.Errorf("no reader: %v", err)
	}

	regular := filepath.Join(t.TempDir(), "plain")
	os.WriteFile(regular, nil, 0600)
	if _, err := (&FIFOSender{Path: regular}).Send("list"); err == nil || !strings.Contains(err.Error(), "isn't a FIFO") {
		t.Errorf("regular file: %v", err)
	}
	if err := (&FIFOSender{Path: filepath.Join(t.TempDir(), "missing")}).Check(); !os.IsNotExist(err) {
		t.Errorf("missing: %v", err)
	}

	path := makeFIFO(t)
	readFIFO(t, path)
	s := &FIFOSender{Path: path}
	if _, err := s.Send("say a\nstop"); err == nil {
		t.Error("line break accepted")
	}
	if _, err := s.Send(strings.Repeat("x", pipeBuf)); err == nil {
		t.Error("over-long command accepted")
	}
}

// A server that has stopped reading: the pipe fills, and Send must fail
// straight away rather than wait for room.
func TestFIFOSenderFullPipe(t *testing.T) {
	path := makeFIFO(t)
	// Held open for reading, like systemd does, but never read
	rd, err := syscall.Open(path, syscall.O_RDWR|syscall.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.Close(rd) })

	s := &FIFOSender{Path: path}
	line := strings.Repeat("x", 1000)
	done := make(chan error, 1)
	go func() {
		for i := 0; i < 1000; i++ { // a pipe holds 64 KiB at most
			if _, err := s.Send(line); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "isn't reading") {
			t.Errorf("Send on a full pipe = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Send blocked on a full pipe")
	}
}
