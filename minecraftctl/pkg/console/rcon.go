package console

import (
	"errors"
	"fmt"

	"github.com/paul/minecraftctl/pkg/rcon"
)

// ErrAuth means the server rejected the RCON password.
var ErrAuth = errors.New("RCON authentication failed")

// rconConn is the part of *rcon.Client the sender uses.
type rconConn interface {
	Send(command string) (string, error)
	Close() error
}

// RconSender sends commands over RCON, which works from another machine as
// well as on the instance. It dials on first use, and after a failed command
// it drops the connection and dials again before the next one, so a server
// restart costs one failed command rather than the whole session. A failed
// command is never resent: it may have run before the connection broke.
type RconSender struct {
	dial func() (rconConn, error)
	conn rconConn
}

// NewRconSender returns a sender for the server at host:port.
func NewRconSender(host string, port int, password string) *RconSender {
	return &RconSender{dial: func() (rconConn, error) {
		return rcon.NewClientWithConfig(host, port, password)
	}}
}

// Connect dials now, so a wrong address or password shows up before the
// prompt does.
func (s *RconSender) Connect() error {
	if s.conn != nil {
		return nil
	}
	conn, err := s.dial()
	if err != nil {
		if rcon.IsAuthError(err) {
			return fmt.Errorf("%w: %v", ErrAuth, err)
		}
		return err
	}
	s.conn = conn
	return nil
}

func (s *RconSender) Send(command string) (string, error) {
	if err := s.Connect(); err != nil {
		return "", err
	}
	reply, err := s.conn.Send(command)
	if err != nil {
		_ = s.conn.Close()
		s.conn = nil
		return "", fmt.Errorf("%w (will reconnect for the next command)", err)
	}
	return reply, nil
}

func (s *RconSender) Close() error {
	if s.conn == nil {
		return nil
	}
	err := s.conn.Close()
	s.conn = nil
	return err
}
