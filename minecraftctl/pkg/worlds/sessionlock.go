package worlds

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// SessionLockFile is the lock file Minecraft keeps in a save directory.
const SessionLockFile = "session.lock"

// ErrWorldInUse is returned by AcquireSessionLock when another process (a
// running server) holds the world's session.lock.
var ErrWorldInUse = errors.New("world is open by a running server (session.lock is locked)")

// AcquireSessionLock takes the same exclusive lock Minecraft holds on
// <saveDir>/session.lock while a world is open, so no server can open the
// world until release is called (and this fails if one already has).
//
// Minecraft locks with Java's FileChannel.tryLock, which on Linux and macOS is
// a POSIX fcntl record lock (F_SETLK), not flock, so that's what this uses.
// fcntl locks belong to the process and are dropped when the process closes
// ANY descriptor for the file, so nothing else in this process may open
// session.lock while the lock is held. The file is never written or truncated
// (Minecraft writes its own contents); it's created if missing, and when
// running as root a newly created file is chowned to the save dir's owner so
// it stays owned by the minecraft user.
func AcquireSessionLock(saveDir string) (release func() error, err error) {
	path := filepath.Join(saveDir, SessionLockFile)
	_, statErr := os.Stat(path)
	created := errors.Is(statErr, os.ErrNotExist)

	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	if created && os.Geteuid() == 0 {
		if err := chownLike(path, saveDir); err != nil {
			f.Close()
			return nil, err
		}
	}

	lk := syscall.Flock_t{Type: syscall.F_WRLCK, Whence: 0, Start: 0, Len: 0}
	if err := syscall.FcntlFlock(f.Fd(), syscall.F_SETLK, &lk); err != nil {
		f.Close()
		if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EACCES) {
			return nil, ErrWorldInUse
		}
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}

	// Closing the descriptor releases the lock.
	return f.Close, nil
}

// chownLike sets path's owner and group to those of ref.
func chownLike(path, ref string) error {
	info, err := os.Stat(ref)
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	if err := os.Chown(path, int(st.Uid), int(st.Gid)); err != nil {
		return fmt.Errorf("chown %s: %w", path, err)
	}
	return nil
}
