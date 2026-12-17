# Server console: stdout events, stdin FIFO, interactive console

Goal: a "screen -r" style way into the running server (watch logs, run commands), plus the side benefits of treating the server's stdin and stdout as interfaces. Nothing here is built yet; this is the spec to come back to.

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

## Suggested order
1. Option 1, event parsing plus ready detection (small, no risk).
2. Option 2, the console plus the autoshutdown lock.
3. Option 3, the FIFO, mainly for a robust stop and an RCON-free fallback.
4. Option 4, only if a web console becomes a goal.

## Open questions
- Should the event history live on the instance volume, in S3, or in CloudWatch?
- Should the console default to the active world, or require a world name?
- Is dropping RCON entirely ever a goal, or is it always kept for queries?
