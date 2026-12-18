package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"

	"github.com/paul/minecraftctl/pkg/config"
	"github.com/paul/minecraftctl/pkg/console"
	"github.com/paul/minecraftctl/pkg/systemd"
	"github.com/paul/minecraftctl/pkg/worlds"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

var (
	consoleNoLogs bool
	consoleLines  int
	consoleYes    bool
)

// Swapped out in tests.
var (
	consoleRunningWorlds = worlds.RunningWorlds
	consoleLockPath      = console.LockPath
	consoleTailLog       = console.TailLog
)

// ConsoleCmd opens an interactive console on the server.
var ConsoleCmd = &cobra.Command{
	Use:   "console [world]",
	Short: "Interactive server console over RCON",
	Long: `Open an interactive console: each line typed is sent to the server over RCON
and the reply is printed. Run on the instance, it also follows the world's log
(journalctl) above the prompt, and holds ` + console.LockPath + ` so
autoshutdown leaves the server up while the console is open.

The world defaults to the one running; naming one only picks whose log to
follow, since RCON reaches whichever world is up.

From another machine, point it at RCON with --rcon-host/--rcon-port/
--rcon-password (or RCON_HOST/RCON_PORT/RCON_PASSWORD), e.g. through an SSM
port-forward to 25575. There's no log or autoshutdown hold remotely.

"stop" asks for confirmation (--yes skips it). Ctrl-D, Ctrl-C or .exit leaves.
With input piped in, lines are sent one by one and no log is followed.`,
	Args:              cobra.MaximumNArgs(1),
	ValidArgsFunction: worldCompletionFunc,
	RunE:              runConsole,
}

func init() {
	ConsoleCmd.Flags().BoolVar(&consoleNoLogs, "no-logs", false, "don't follow the server log")
	ConsoleCmd.Flags().IntVarP(&consoleLines, "lines", "n", 10, "recent log lines to show on start")
	ConsoleCmd.Flags().BoolVarP(&consoleYes, "yes", "y", false, "send stop without asking")
}

func runConsole(cmd *cobra.Command, args []string) error {
	cfg := config.Get()

	// On the instance when RCON is local and systemd shows a world up; a
	// port-forward from a laptop is local too, but there's no world unit there.
	var running []string
	if isLoopbackHost(cfg.Rcon.Host) {
		running, _ = consoleRunningWorlds()
	}
	onServer := len(running) > 0
	world := ""
	if onServer {
		world = running[0]
	}
	if len(args) == 1 {
		if onServer && !slices.Contains(running, args[0]) {
			log.Warn().Str("world", args[0]).Strs("running", running).Msg("world isn't running; RCON reaches the running one")
		}
		world = args[0]
	}

	sender := console.NewRconSender(cfg.Rcon.Host, cfg.Rcon.Port, cfg.Rcon.Password)
	defer sender.Close()
	if err := sender.Connect(); err != nil {
		return err
	}

	if onServer {
		release, err := console.HoldLock(consoleLockPath)
		if err != nil {
			log.Warn().Err(err).Msg("autoshutdown won't wait for this console")
		} else {
			defer release()
		}
	}

	interactive := term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))
	followLogs := onServer && world != "" && interactive && !consoleNoLogs

	where := fmt.Sprintf("%s:%d", cfg.Rcon.Host, cfg.Rcon.Port)
	if world != "" {
		where += ", world " + world
	}
	if interactive {
		fmt.Fprintf(os.Stderr, "Connected to %s. Type .help for commands, Ctrl-D to leave.\n", where)
	}

	session := &console.Session{Sender: sender}
	if interactive {
		state, err := term.MakeRaw(int(os.Stdin.Fd()))
		if err != nil {
			return fmt.Errorf("setting up the terminal: %w", err)
		}
		defer term.Restore(int(os.Stdin.Fd()), state)
		ti := console.NewTermInput(struct {
			io.Reader
			io.Writer
		}{os.Stdin, os.Stdout})
		session.In, session.Out = ti, ti
		if !consoleYes {
			session.Confirm = console.ConfirmWith(ti, ti)
		}
	} else {
		session.In = console.NewPlainInput(os.Stdin)
		session.Out = &console.SyncWriter{W: os.Stdout}
		if !consoleYes {
			session.Confirm = func() bool {
				fmt.Fprintln(os.Stderr, "Not sending stop without a terminal to confirm it; pass --yes.")
				return false
			}
		}
	}

	if followLogs {
		// Stopped (and waited for) before the terminal is restored.
		ctx, cancel := context.WithCancel(cmd.Context())
		done := make(chan struct{})
		unit := systemd.FormatUnitName("minecraft", world, systemd.UnitService)
		go func() {
			defer close(done)
			if err := consoleTailLog(ctx, unit, consoleLines, session.Out); err != nil {
				fmt.Fprintf(session.Out, "log stopped: %v\n", err)
			}
		}()
		defer func() { cancel(); <-done }()
	}

	return session.Run()
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
