package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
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
	oldRunning, oldLock, oldTail := consoleRunningWorlds, consoleLockPath, consoleTailLog
	consoleRunningWorlds = func() ([]string, error) { return running, nil }
	consoleLockPath = lockPath
	consoleTailLog = func(context.Context, string, int, io.Writer) error {
		t.Error("log followed with piped input")
		return nil
	}
	consoleYes = false
	t.Cleanup(func() {
		consoleRunningWorlds, consoleLockPath, consoleTailLog = oldRunning, oldLock, oldTail
		consoleYes = false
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
