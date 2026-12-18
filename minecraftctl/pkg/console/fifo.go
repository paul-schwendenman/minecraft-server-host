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
	f, err := s.open()
	if err != nil {
		return err
	}
	return f.Close()
}

func (s *FIFOSender) open() (*os.File, error) {
	info, err := os.Stat(s.Path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeNamedPipe == 0 {
		return nil, fmt.Errorf("%s isn't a FIFO", s.Path)
	}
	// O_NONBLOCK: fail rather than hang when nothing reads the FIFO (ENXIO)
	// or the server has stopped reading and the pipe is full (EAGAIN).
	f, err := os.OpenFile(s.Path, os.O_WRONLY|syscall.O_NONBLOCK, 0)
	if errors.Is(err, syscall.ENXIO) {
		return nil, fmt.Errorf("nothing is reading %s (is the world running?)", s.Path)
	}
	return f, err
}

func (s *FIFOSender) Send(command string) (string, error) {
	if strings.ContainsAny(command, "\r\n") {
		return "", errors.New("a command can't contain a line break")
	}
	line := command + "\n"
	if len(line) > pipeBuf {
		return "", fmt.Errorf("command too long for the console FIFO (%d bytes, max %d)", len(line), pipeBuf)
	}
	f, err := s.open()
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := f.WriteString(line); err != nil {
		if errors.Is(err, syscall.EAGAIN) {
			return "", fmt.Errorf("the server isn't reading %s", s.Path)
		}
		return "", fmt.Errorf("writing to %s: %w", s.Path, err)
	}
	return "", nil
}

func (s *FIFOSender) Close() error { return nil }
