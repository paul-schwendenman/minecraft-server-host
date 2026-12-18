package console

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
)

var execCommand = exec.CommandContext

// TailLog follows a unit's journal (message text only, like the server's own
// console) and writes each line to w until ctx is cancelled or journalctl
// exits. lines is how much recent history to show first.
func TailLog(ctx context.Context, unit string, lines int, w io.Writer) error {
	cmd := execCommand(ctx, "journalctl", "-u", unit, "-f", "-o", "cat", "-n", strconv.Itoa(lines), "--no-pager")
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("starting journalctl: %w", err)
	}
	// A Reader rather than a Scanner: no line is too long for it. If reading
	// stopped while journalctl kept running, its pipe would fill and Wait
	// would hang with nothing said, so a read error kills it first.
	r := bufio.NewReader(out)
	var readErr error
	for {
		line, err := r.ReadString('\n')
		if line != "" {
			fmt.Fprintln(w, strings.TrimRight(line, "\n"))
		}
		if err != nil {
			if err != io.EOF {
				readErr = err
				_ = cmd.Process.Kill()
			}
			break
		}
	}
	err = cmd.Wait()
	if ctx.Err() != nil {
		return nil
	}
	if readErr != nil {
		return fmt.Errorf("reading the journal: %w", readErr)
	}
	if err != nil {
		return fmt.Errorf("journalctl: %w", err)
	}
	return nil
}
