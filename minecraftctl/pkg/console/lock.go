package console

import (
	"fmt"
	"os"
	"syscall"
)

// LockPath is held (shared) by every console open on the instance.
// autoshutdown.sh tries an exclusive lock on it and skips shutdown when it
// can't get one, so an open console keeps the box up the way an SSH session
// does; SSM sessions otherwise don't count. minecraft-console-lock.conf
// (tmpfiles.d) creates it at boot: it lives on tmpfs, so nothing survives a
// reboot, and flock releases it if the console dies.
const LockPath = "/run/minecraft-console.lock"

// HoldLock takes a shared lock on path, so several consoles can be open at
// once, and returns the function that releases it. It creates the file if it
// is missing (which only works as root).
func HoldLock(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_RDONLY|os.O_CREATE, 0644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH); err != nil {
		f.Close()
		return nil, fmt.Errorf("locking %s: %w", path, err)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}
