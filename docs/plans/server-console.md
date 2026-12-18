# Server console: stdout events, stdin FIFO, interactive console

Goal: a "screen -r" style way into the running server (watch logs, run commands), plus the side benefits of treating the server's stdin and stdout as interfaces.

RCON is the main transport because it's TCP and works from another machine (over an SSM port-forward to 25575). The FIFO is a local path on the instance, so it's an extra on-instance mode and an RCON-free fallback, not a replacement.

## Phased implementation

### Phase 1: `minecraftctl console` over RCON (done)
- A prompt that sends each line over RCON and prints the reply. It has line editing and history when stdin is a terminal and reads plain lines otherwise.
- A `sender` interface in the console (`Send(cmd) (reply, error)`) so the FIFO can be added later. The only implementation for now is RCON, which reconnects once if the connection dropped.
- A journal tail (`journalctl -u minecraft@<world> -f -o cat`) for output, on by default when the host is local and a world is running. `--no-logs` turns it off. Remote hosts get only the RCON replies.
- The world defaults to the one that's running. A world argument picks one explicitly.
- Asks for confirmation before `stop`. Ctrl-D, `.exit` or `.quit` leaves.
- Holds a shared flock on `/run/minecraft-console.lock` while it runs locally. autoshutdown skips shutdown while any console holds it. The file comes from tmpfiles.d. Several consoles can be open at once.
- Remote use goes through the existing `--rcon-host/--rcon-port/--rcon-password` flags (or the `RCON_*` env vars).

### Phase 2: stdin FIFO (done, tested on the test instance)
- `minecraft@.socket` with `ListenFIFO=/run/minecraft/%i.stdin` (0660, group minecraft). The service has `Requires=`/`Sockets=` on it and `StandardInput=socket`, with output set back to the journal. The socket has `PartOf=` on the service. `BindsTo=` was tried first and broke crash recovery on the test instance: it stopped the socket when java died, and `Requires=` turned that into a stop job that cancelled `Restart=`. With `PartOf=`, a socket left listening after a `stop` typed at the console would start the world on the next write, so the console refuses to write to a stopped world's FIFO.
- ExecStop is `/usr/local/libexec/minecraft/stop %i $MAINPID` (`minecraft-stop.sh`). It writes say/save-all/stop to the FIFO (RCON if that fails), then waits for java to exit, so a clean stop exits 0 instead of 143. A stop written while the world is still booting is lost (seen on the test instance; it hung until the 5 min timeout), so it resends `stop` every 10s while java runs, at most 6 times. SIGTERM stays as the last resort.
- The console has `--via auto|rcon|fifo`. `auto` uses RCON and falls back to the FIFO on the instance when RCON can't connect. With the FIFO, answers only show up in the log.
- Known gap: provisioning the new unit onto a box with a world already running breaks that world's ExecStop/ExecStopPost ("Expected exactly one socket") until it's restarted. AMI builds aren't affected.

### Phase 3: events from the journal
- Parse the tail into events: ready, join, leave, death, chat, lag.
- `world switch` and the health check wait for "ready" instead of polling.

### Phase 4: remote convenience
- A laptop wrapper that opens the SSM port-forward and runs `minecraftctl console --rcon-host 127.0.0.1`.
- A remote log source (SSM stream, CloudWatch or events in S3), plus some kind of keep-alive, since the console lock is local only.

### Later, only if wanted
- Option 4 below (a supervisor process) for a web console or multi-attach.

# Research notes

## Today
- `minecraft@.service` runs `java ... nogui`, with stdout going to journald and no stdin attached.
- RCON is used for everything: ExecStop/ExecReload, autoshutdown's player count, and `minecraftctl rcon`.
- `config sync` runs before every start to keep the RCON password in line with /etc/minecraft.env.
- SSM Session Manager works (#205), but its sessions don't hold off autoshutdown.

## Option 1: use the journal stream (no unit changes)
- New `pkg/console` (name TBD): follows `journalctl -u minecraft@<world> -f -o cat` and parses lines into events.
- Events: ready (`Done (Xs)!`), join, leave, death, advancement, chat, lag (`Can't keep up!`).
- Uses: `world switch` and the health check wait for "ready" instead of polling.
- Uses: player session history and last-seen, possibly pushed to S3 for the UI.
- Later, maybe: autoshutdown driven by join/leave events, with RCON `list` kept as the source of truth.
- Risk: log formats change between Minecraft versions, so the parsers need tests against sample lines from each supported version.

## Option 2: interactive console over RCON (the original idea)
- `minecraftctl console [world]`: journal tail for output, plus a readline prompt that sends each line over RCON.
- Ask for confirmation before `stop`; Ctrl-D or `.exit` leaves.
- A laptop wrapper: `aws ssm start-session ... AWS-StartInteractiveCommand "sudo minecraftctl console"`.
- Hold `/run/minecraft-console.lock` while the console is open; autoshutdown skips shutdown while it's held (same pattern as the switch lock).

## Option 3: a stdin FIFO alongside RCON
- `minecraft@.socket` with `ListenFIFO=/run/minecraft/%i.stdin`; the service adds `Sockets=` and `StandardInput=socket`.
- systemd keeps the FIFO open, so java never sees EOF; writers come and go, and lines under 4 KB are atomic.
- The FIFO's group permissions decide who can run commands (minecraft group).
- ExecStop writes `stop` to the FIFO, which no longer depends on RCON. This also needs a decision on whether SIGTERM stays as the fallback.
- The console from option 2 can fall back to the FIFO when RCON auth fails.
- Keep RCON for anything that needs a reply (list, status, the UI player count).
- To verify: how systemd orders the socket and service for template units, and what the server does if stdin closes anyway.

## Option 4: a supervisor process (the big version)
- `minecraftctl run` replaces `java` in ExecStart and owns java's stdin and stdout.
- It serves a unix socket API: attach (several consoles at once), send, and subscribe to events.
- That makes a web console in the manager UI possible (through a Lambda, an SSM tunnel, or something else).
- Cost: a new process on the critical path; if the supervisor crashes, the server goes down. Signal and exit-code handling needs care (SuccessExitStatus=143).
- Only worth it if a web console or multi-attach is wanted.

## Open questions
- Should the event history live on the instance volume, in S3, or in CloudWatch?
- Should the console default to the active world, or require a world name?
- Is dropping RCON entirely ever a goal, or is it always kept for queries?
