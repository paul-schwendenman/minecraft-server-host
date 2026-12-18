package console

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os/exec"
	"strconv"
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
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		fmt.Fprintln(w, sc.Text())
	}
	err = cmd.Wait()
	if ctx.Err() != nil {
		return nil
	}
	if err != nil {
		return fmt.Errorf("journalctl: %w", err)
	}
	return nil
}
