package worlds

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const sessionLockHelperEnv = "WORLDS_SESSION_LOCK_HELPER_DIR"

// TestSessionLockHelperProcess is not a real test: holdSessionLockInChild runs
// the test binary with this test selected so the lock is held by another
// process (fcntl locks never conflict within one process). It prints "locked"
// or "error: ..." and holds the lock until stdin closes.
func TestSessionLockHelperProcess(t *testing.T) {
	dir := os.Getenv(sessionLockHelperEnv)
	if dir == "" {
		t.Skip("helper process only")
	}
	release, err := AcquireSessionLock(dir)
	if err != nil {
		fmt.Println("error:", err)
		os.Exit(0)
	}
	fmt.Println("locked")
	io.Copy(io.Discard, os.Stdin)
	release()
	os.Exit(0)
}

// holdSessionLockInChild starts a child process that tries to lock dir's
// session.lock. It returns the child's status line and a func that makes
// the child release the lock and exit.
func holdSessionLockInChild(t *testing.T, dir string) (status string, stop func()) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestSessionLockHelperProcess$")
	cmd.Env = append(os.Environ(), sessionLockHelperEnv+"="+dir)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatalf("helper: %v", err)
	}
	stop = func() {
		stdin.Close()
		cmd.Wait()
	}
	t.Cleanup(stop)
	return strings.TrimSpace(line), stop
}

func TestAcquireSessionLock(t *testing.T) {
	dir := t.TempDir()
	release, err := AcquireSessionLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(dir, SessionLockFile)); err != nil || info.Size() != 0 {
		t.Errorf("session.lock should be created empty: %v %v", info, err)
	}

	// Another process can't take it while held
	if status, _ := holdSessionLockInChild(t, dir); !strings.Contains(status, ErrWorldInUse.Error()) {
		t.Errorf("child while held = %q, want %q", status, ErrWorldInUse)
	}

	// ...and can once released
	if err := release(); err != nil {
		t.Fatal(err)
	}
	if status, _ := holdSessionLockInChild(t, dir); status != "locked" {
		t.Errorf("child after release = %q, want locked", status)
	}
}

func TestAcquireSessionLockHeldByOtherProcess(t *testing.T) {
	dir := t.TempDir()
	// Minecraft's own contents must survive
	lockPath := filepath.Join(dir, SessionLockFile)
	if err := os.WriteFile(lockPath, []byte("\u2603"), 0o644); err != nil {
		t.Fatal(err)
	}
	status, stop := holdSessionLockInChild(t, dir)
	if status != "locked" {
		t.Fatalf("child = %q", status)
	}
	if _, err := AcquireSessionLock(dir); !errors.Is(err, ErrWorldInUse) {
		t.Fatalf("err = %v, want ErrWorldInUse", err)
	}

	stop()
	release, err := AcquireSessionLock(dir)
	if err != nil {
		t.Fatalf("after child exit: %v", err)
	}
	release()
	if b, _ := os.ReadFile(lockPath); string(b) != "\u2603" {
		t.Errorf("session.lock contents changed: %q", b)
	}
}

func TestAcquireSessionLockMissingDir(t *testing.T) {
	if _, err := AcquireSessionLock(filepath.Join(t.TempDir(), "nope")); err == nil {
		t.Error("want error for missing save dir")
	}
}
