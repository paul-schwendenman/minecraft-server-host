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
	consoleVia    string
)

// Swapped out in tests.
var (
	consoleRunningWorlds = worlds.RunningWorlds
	consoleLockPath      = console.LockPath
	consoleTailLog       = console.TailLog
	consoleFIFOPath      = console.FIFOPath
)

// ConsoleCmd opens an interactive console on the server.
var ConsoleCmd = &cobra.Command{
	Use:   "console [world]",
	Short: "Interactive server console (RCON, or the server's stdin)",
	Long: `Open an interactive console: each line typed is sent to the server over RCON
and the reply is printed. Run on the instance, it also follows the world's log
(journalctl) above the prompt, and holds ` + console.LockPath + ` so
autoshutdown leaves the server up while the console is open.

On the instance, commands can also go to the server's stdin through
` + console.FIFODir + `/<world>.stdin (minecraft@.socket), as if typed at its
own console. That needs no RCON password, but the answers only show up in the
log. --via picks the transport: rcon, fifo, or auto (the default), which uses
RCON and falls back to the FIFO on the instance when RCON can't connect (say,
a password mismatch).

The world defaults to the one running. Naming one picks whose log to follow
and, with the FIFO, whose stdin to write to; RCON reaches whichever world is up.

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
	ConsoleCmd.Flags().StringVar(&consoleVia, "via", "auto", "transport: auto, rcon or fifo")
	_ = ConsoleCmd.RegisterFlagCompletionFunc("via", cobra.FixedCompletions([]string{"auto", "rcon", "fifo"}, cobra.ShellCompDirectiveNoFileComp))
}

func runConsole(cmd *cobra.Command, args []string) error {
	cfg := config.Get()

	if consoleVia != "auto" && consoleVia != "rcon" && consoleVia != "fifo" {
		return fmt.Errorf("--via must be auto, rcon or fifo, not %q", consoleVia)
	}

	// On the instance when RCON is local (or the FIFO is asked for) and
	// systemd shows a world up; a port-forward from a laptop is local too, but
	// there's no world unit there.
	var running []string
	if isLoopbackHost(cfg.Rcon.Host) || consoleVia == "fifo" {
		running, _ = consoleRunningWorlds()
	}
	onServer := len(running) > 0
	world := ""
	if onServer {
		world = running[0]
	}
	if len(args) == 1 {
		if onServer && !slices.Contains(running, args[0]) {
			log.Warn().Str("world", args[0]).Strs("running", running).Msg("world isn't running")
		}
		world = args[0]
	}

	sender, where, err := pickConsoleSender(cfg, running, world)
	if err != nil {
		return err
	}
	defer sender.Close()
	_, viaFIFO := sender.(*console.FIFOSender)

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

	if world != "" {
		where += ", world " + world
	}
	if interactive {
		fmt.Fprintf(os.Stderr, "Connected to %s. Type .help for commands, Ctrl-D to leave.\n", where)
	}
	if viaFIFO {
		if followLogs {
			fmt.Fprintln(os.Stderr, "Commands go to the server's stdin; its answers appear in the log.")
		} else {
			fmt.Fprintf(os.Stderr, "Commands go to the server's stdin; its answers appear only in its log (minecraftctl world logs %s).\n", world)
		}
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

// pickConsoleSender connects the transport --via asks for and describes
// where it goes.
func pickConsoleSender(cfg *config.GlobalConfig, running []string, world string) (console.Sender, string, error) {
	onServer := len(running) > 0
	rconAt := fmt.Sprintf("%s:%d", cfg.Rcon.Host, cfg.Rcon.Port)
	fifo := func() (console.Sender, string, error) {
		if world == "" {
			return nil, "", fmt.Errorf("no world is running, so there's no stdin FIFO to write to")
		}
		// A stopped world's socket can still be listening (after `stop` was
		// typed at its console), and a write to it would start the world.
		if !slices.Contains(running, world) {
			return nil, "", fmt.Errorf("world %s isn't running; not writing to its stdin FIFO, which would start it", world)
		}
		f := &console.FIFOSender{Path: consoleFIFOPath(world)}
		if err := f.Check(); err != nil {
			return nil, "", err
		}
		return f, f.Path, nil
	}

	if consoleVia == "fifo" {
		return fifo()
	}
	r := console.NewRconSender(cfg.Rcon.Host, cfg.Rcon.Port, cfg.Rcon.Password)
	rconErr := r.Connect()
	if rconErr == nil {
		return r, rconAt, nil
	}
	if consoleVia == "rcon" || !onServer {
		return nil, "", rconErr
	}
	f, where, err := fifo()
	if err != nil {
		log.Debug().Err(err).Msg("stdin FIFO unavailable too")
		return nil, "", rconErr
	}
	log.Warn().Err(rconErr).Msg("RCON unavailable; using the server's stdin instead")
	return f, where, nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
