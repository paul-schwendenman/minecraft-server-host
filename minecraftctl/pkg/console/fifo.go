package console

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// FIFODir holds each world's stdin FIFO, made by minecraft@.socket
// (ListenFIFO=). systemd keeps the FIFO open for as long as the world runs,
// so java never sees EOF and writers can come and go.
const FIFODir = "/run/minecraft"

// pipeBuf is the most a single FIFO write is guaranteed to be atomic for
// (PIPE_BUF), so lines from two writers can't interleave.
const pipeBuf = 4096

// FIFOPath is where a world's stdin FIFO lives.
func FIFOPath(world string) string {
	return filepath.Join(FIFODir, world+".stdin")
}

// FIFOSender writes commands to the server's stdin, as if typed at its
// console. It needs no password and works when RCON doesn't, but only on
// the instance, and the server's answer goes to its log, not back here:
// Send always returns an empty reply.
type FIFOSender struct {
	Path string
}

// Check reports whether the FIFO is there and something is reading it.
func (s *FIFOSender) Check() error {
	fd, err := s.open()
	if err != nil {
		return err
	}
	return syscall.Close(fd)
}

// open returns a raw non-blocking descriptor, so a write fails rather than
// hangs when nothing reads the FIFO (ENXIO) or the server has stopped reading
// and the pipe is full (EAGAIN). Not an *os.File: on Linux, os registers a
// FIFO with the runtime poller, and a write then waits for room however the
// descriptor was opened.
func (s *FIFOSender) open() (int, error) {
	info, err := os.Stat(s.Path)
	if err != nil {
		return -1, err
	}
	if info.Mode()&os.ModeNamedPipe == 0 {
		return -1, fmt.Errorf("%s isn't a FIFO", s.Path)
	}
	fd, err := syscall.Open(s.Path, syscall.O_WRONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if errors.Is(err, syscall.ENXIO) {
		return -1, fmt.Errorf("nothing is reading %s (is the world running?)", s.Path)
	}
	if err != nil {
		return -1, &os.PathError{Op: "open", Path: s.Path, Err: err}
	}
	return fd, nil
}

func (s *FIFOSender) Send(command string) (string, error) {
	if strings.ContainsAny(command, "\r\n") {
		return "", errors.New("a command can't contain a line break")
	}
	line := command + "\n"
	if len(line) > pipeBuf {
		return "", fmt.Errorf("command too long for the console FIFO (%d bytes, max %d)", len(line), pipeBuf)
	}
	fd, err := s.open()
	if err != nil {
		return "", err
	}
	defer syscall.Close(fd)
	// Under PIPE_BUF, a write is all or nothing: never a partial line.
	for {
		_, err = syscall.Write(fd, []byte(line))
		if err != syscall.EINTR {
			break
		}
	}
	if errors.Is(err, syscall.EAGAIN) {
		return "", fmt.Errorf("the server isn't reading %s (its input is full)", s.Path)
	}
	if err != nil {
		return "", fmt.Errorf("writing to %s: %w", s.Path, err)
	}
	return "", nil
}

func (s *FIFOSender) Close() error { return nil }
