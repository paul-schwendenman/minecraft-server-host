package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/paul/minecraftctl/pkg/console"
)

// withStdin feeds input to the command as piped (non-terminal) stdin.
func withStdin(t *testing.T, input string) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	go func() { io.WriteString(w, input); w.Close() }()
	old := os.Stdin
	os.Stdin = r
	t.Cleanup(func() { os.Stdin = old; r.Close() })
}

func stubConsoleServer(t *testing.T, running []string) string {
	t.Helper()
	lockPath := filepath.Join(t.TempDir(), "console.lock")
	oldRunning, oldLock, oldTail, oldFIFO := consoleRunningWorlds, consoleLockPath, consoleTailLog, consoleFIFOPath
	consoleRunningWorlds = func() ([]string, error) { return running, nil }
	consoleLockPath = lockPath
	consoleTailLog = func(context.Context, string, int, io.Writer) error {
		t.Error("log followed with piped input")
		return nil
	}
	consoleFIFOPath = func(world string) string { return filepath.Join(filepath.Dir(lockPath), world+".stdin") }
	consoleYes, consoleVia = false, "auto"
	t.Cleanup(func() {
		consoleRunningWorlds, consoleLockPath, consoleTailLog, consoleFIFOPath = oldRunning, oldLock, oldTail, oldFIFO
		consoleYes, consoleVia = false, "auto"
	})
	return lockPath
}

func TestConsolePipedInput(t *testing.T) {
	received := startFakeRcon(t)
	lockPath := stubConsoleServer(t, []string{"default"})
	withStdin(t, "list\n/say hello\nstop\n")

	out, err := captureWorldStdout(t, func() error { return ConsoleCmd.RunE(ConsoleCmd, nil) })
	if err != nil {
		t.Fatal(err)
	}
	if out != "There are 0 of a max of 20 players online:\nsaid: hello\n" {
		t.Errorf("output %q", out)
	}
	// stop isn't sent without a terminal to confirm it, or --yes
	if got := strings.Join(received(), "|"); got != "list|say hello" {
		t.Errorf("server received %q", got)
	}
	if _, err := os.Stat(lockPath); err != nil {
		t.Errorf("console lock not taken on the server: %v", err)
	}
}

func TestConsoleYesSendsStop(t *testing.T) {
	received := startFakeRcon(t)
	stubConsoleServer(t, nil)
	consoleYes = true
	withStdin(t, "stop\n")

	if _, err := captureWorldStdout(t, func() error { return ConsoleCmd.RunE(ConsoleCmd, nil) }); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(received(), "|"); got != "stop" {
		t.Errorf("server received %q", got)
	}
}

func TestConsoleNoLockOffServer(t *testing.T) {
	startFakeRcon(t)
	lockPath := stubConsoleServer(t, nil) // no world unit: a laptop with a port-forward
	withStdin(t, "")

	if _, err := captureWorldStdout(t, func() error { return ConsoleCmd.RunE(ConsoleCmd, nil) }); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		t.Errorf("lock taken off the server (stat err %v)", err)
	}
}

func TestConsoleBadPassword(t *testing.T) {
	startFakeRcon(t)
	stubConsoleServer(t, nil)
	t.Setenv("RCON_PASSWORD", "wrong")
	setupWorldTestConfig(t, t.TempDir())
	withStdin(t, "list\n")

	err := ConsoleCmd.RunE(ConsoleCmd, nil)
	if err == nil || !strings.Contains(err.Error(), console.ErrAuth.Error()) {
		t.Errorf("err = %v, want auth failure", err)
	}
}

func TestIsLoopbackHost(t *testing.T) {
	for host, want := range map[string]bool{
		"127.0.0.1": true, "localhost": true, "::1": true,
		"10.0.0.5": false, "mc.example.com": false,
	} {
		if got := isLoopbackHost(host); got != want {
			t.Errorf("isLoopbackHost(%q) = %v", host, got)
		}
	}
}

// serveFIFO makes the world's stdin FIFO next to the stubbed lock, held open
// like systemd holds it, and returns what's been written to it so far.
func serveFIFO(t *testing.T, world string) func() []string {
	t.Helper()
	path := consoleFIFOPath(world)
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	// O_RDWR|O_NONBLOCK: open without waiting for a writer, and read only
	// what's there (a read deadline doesn't work on a FIFO on every OS).
	fd, err := syscall.Open(path, syscall.O_RDWR|syscall.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.Close(fd) })
	return func() []string {
		var data []byte
		buf := make([]byte, 4096)
		for {
			n, err := syscall.Read(fd, buf)
			if n <= 0 || err != nil {
				break
			}
			data = append(data, buf[:n]...)
		}
		if len(data) == 0 {
			return nil
		}
		return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	}
}

func TestConsoleFallsBackToFIFO(t *testing.T) {
	received := startFakeRcon(t)
	stubConsoleServer(t, []string{"default"})
	written := serveFIFO(t, "default")
	t.Setenv("RCON_PASSWORD", "wrong")
	setupWorldTestConfig(t, t.TempDir())
	withStdin(t, "list\nsay hi\n")

	out, err := captureWorldStdout(t, func() error { return ConsoleCmd.RunE(ConsoleCmd, nil) })
	if err != nil {
		t.Fatal(err)
	}
	if out != "" {
		t.Errorf("output %q: the FIFO has no replies", out)
	}
	if got := strings.Join(written(), "|"); got != "list|say hi" {
		t.Errorf("FIFO got %q", got)
	}
	if len(received()) != 0 {
		t.Errorf("RCON got %v", received())
	}
}

func TestConsoleViaFIFO(t *testing.T) {
	received := startFakeRcon(t)
	stubConsoleServer(t, []string{"default"})
	written := serveFIFO(t, "default")
	consoleVia = "fifo"
	withStdin(t, "list\n")

	if _, err := captureWorldStdout(t, func() error { return ConsoleCmd.RunE(ConsoleCmd, nil) }); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(written(), "|"); got != "list" || len(received()) != 0 {
		t.Errorf("FIFO got %q, RCON got %v", got, received())
	}
}

func TestConsoleNoFallbackOffServerOrViaRcon(t *testing.T) {
	for _, tc := range []struct {
		name    string
		via     string
		running []string
	}{{"off server", "auto", nil}, {"via rcon", "rcon", []string{"default"}}} {
		t.Run(tc.name, func(t *testing.T) {
			startFakeRcon(t)
			stubConsoleServer(t, tc.running)
			serveFIFO(t, "default")
			consoleVia = tc.via
			t.Setenv("RCON_PASSWORD", "wrong")
			setupWorldTestConfig(t, t.TempDir())
			withStdin(t, "list\n")

			err := ConsoleCmd.RunE(ConsoleCmd, nil)
			if err == nil || !strings.Contains(err.Error(), console.ErrAuth.Error()) {
				t.Errorf("err = %v, want the RCON auth failure", err)
			}
		})
	}
}

func TestConsoleViaFIFONoWorld(t *testing.T) {
	stubConsoleServer(t, nil)
	setupWorldTestConfig(t, t.TempDir())
	consoleVia = "fifo"
	if err := ConsoleCmd.RunE(ConsoleCmd, nil); err == nil || !strings.Contains(err.Error(), "no world is running") {
		t.Errorf("err = %v", err)
	}
	consoleVia = "telnet"
	if err := ConsoleCmd.RunE(ConsoleCmd, nil); err == nil || !strings.Contains(err.Error(), "--via") {
		t.Errorf("err = %v", err)
	}
}

// A stopped world's socket may still be listening, and a write would start
// the world: the console won't write to it, even when asked by name.
func TestConsoleViaFIFOStoppedWorld(t *testing.T) {
	stubConsoleServer(t, []string{"other"})
	written := serveFIFO(t, "default")
	setupWorldTestConfig(t, t.TempDir())
	consoleVia = "fifo"
	withStdin(t, "list\n")

	err := ConsoleCmd.RunE(ConsoleCmd, []string{"default"})
	if err == nil || !strings.Contains(err.Error(), "isn't running") {
		t.Errorf("err = %v", err)
	}
	if got := written(); len(got) != 0 {
		t.Errorf("FIFO got %q", got)
	}
}
