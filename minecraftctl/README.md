# minecraftctl

A CLI tool for managing Minecraft worlds, maps, and RCON commands. Built with Go, Cobra, Viper, and Zerolog.

## Features

- **World Management**: List, inspect, and create Minecraft worlds
- **Map Building**: Build static maps using uNmINeD based on per-world `map-config.yml` files
- **RCON Integration**: Send commands to Minecraft servers via RCON
- **JAR Management**: Download, list, and verify Minecraft server JAR files with checksum support
- **Configurable**: Support for global config, environment variables, and per-world settings

## Installation

### From GitHub Releases (Recommended)

Install the latest release with a single command:

```bash
curl -fsSL https://raw.githubusercontent.com/paul-schwendenman/minecraft-server-host/master/minecraftctl/install.sh | bash
```

To also install man pages and shell completions:

```bash
curl -fsSL https://raw.githubusercontent.com/paul-schwendenman/minecraft-server-host/master/minecraftctl/install.sh | INSTALL_MAN=1 INSTALL_COMPLETIONS=1 bash
```

### From Source

```bash
make build
sudo make install
```

Or build manually:

```bash
go build -ldflags "-X github.com/paul/minecraftctl/internal/version.Version=$(git describe --tags --always --dirty)" -o minecraftctl ./cmd/minecraftctl
```

## Configuration

Configuration can be provided via:

1. CLI flags (highest priority)
2. Environment variables (e.g., `MINECRAFT_WORLDS_DIR`, `MINECRAFT_RCON_HOST`)
3. Config file (`/etc/minecraftctl.yml` or `~/.config/minecraftctl.yml`)
4. Defaults

### Environment Variables

- `MINECRAFT_WORLDS_DIR` - Directory containing Minecraft worlds (default: `/srv/minecraft-server`)
- `MINECRAFT_MAPS_DIR` - Directory for map output (default: `/srv/minecraft-server/maps`)
- `MINECRAFT_JARS_DIR` - Directory containing Minecraft server JARs (default: `/opt/minecraft/jars`)
- `MINECRAFT_RCON_HOST` - RCON host (default: `127.0.0.1`)
- `MINECRAFT_RCON_PORT` - RCON port (default: `25575`)
- `MINECRAFT_RCON_PASSWORD` - RCON password

### Example Config File

```yaml
worlds_dir: /srv/minecraft-server
maps_dir: /srv/minecraft-server/maps
jars_dir: /opt/minecraft/jars
rcon:
  host: 127.0.0.1
  port: 25575
  password: ${RCON_PASSWORD}
```

## Usage

### List Worlds

```bash
minecraftctl world list
```

### Show World Info

```bash
minecraftctl world info <world-name>
```

### Create World

```bash
# Create a new world with required version
minecraftctl world create <world-name> --version <version>

# Create a world with a seed
minecraftctl world create <world-name> --version <version> --seed <seed>

# Create a world without map-config.yml
minecraftctl world create <world-name> --version <version> --no-map-config

# Create a world without enabling its systemd timers
minecraftctl world create <world-name> --version <version> --no-systemd

# Example: Create a world with version 1.21.1 and seed
minecraftctl world create vanilla-121 --version 1.21.1 --seed 8675309

# Print the dirs, symlinks, files and timers it would create, creating nothing
minecraftctl world create vanilla-121 --version 1.21.1 --dry-run
```

**Note**: The `world create` command requires:
- The Minecraft server jar to be installed at `/opt/minecraft/jars/minecraft_server_<version>.jar`
- Proper permissions (may require `sudo` for systemd operations)
- RCON configuration (from `/etc/minecraft.env` or config file)

### Register World

```bash
# Register an existing world's systemd timers
minecraftctl world register <world-name>
```

The `world register` command is used to "reattach" an existing world to a new server instance. This is particularly useful when booting from an existing EBS world volume. It:

- Reloads systemd daemon
- Enables `minecraft-map-build@<world>.timer` (not started: it requires `minecraft@<world>.service`, so it starts with the world)
- Enables and starts `minecraft-map-build-daily@<world>.timer` (builds the world's `schedule: daily` maps once a day, whether or not the world is running)
- Enables and starts `minecraft-world-backup@<world>.timer`
- Enables and starts `minecraft-map-backup@<world>.timer`

`world register` runs from cloud-init after `timers.target`, so the calendar timers (daily map-build and backups) are started as well as enabled; otherwise they'd stay inactive until the next boot. `world create` does the same unless `--no-systemd` is given.

**Note**: The `world register` command does NOT modify any world files (eula.txt, server.properties, map-config.yml, etc.). It only sets up systemd timers for an existing world.

Neither `world create` nor `world register` enables or starts `minecraft@<world>.service`. Only one world can run at a time, so which world starts at boot is decided outside minecraftctl (on the AWS hosts, by `minecraft-active.service` from the `ActiveWorld` instance tag). Use `minecraftctl world switch <world-name>` to change worlds by hand.

### Switch World

```bash
# Stop the running world and start another
sudo minecraftctl world switch <world-name>

# Show what would happen, without changing anything
minecraftctl world switch <world-name> --dry-run

# Switch with players online: warn them, wait 30s, then switch
sudo minecraftctl world switch <world-name> --force --warn-delay 30s
```

`world switch` checks the world can start (valid name, `eula=true`, `enable-rcon=true`, `server.jar` resolves; `world/level.dat` isn't needed), refuses while players are online unless `--force` is given, stops every running `minecraft@*`, starts the new world and waits (up to `--timeout`, default 5m) for it to answer RCON. If it doesn't come up, it's stopped and the previous world is started again. Switching to the world that's already running (and the only one running) does nothing. While it runs it holds `/run/minecraft-switch.lock`, and autoshutdown skips its check.

Exit codes, so scripts can tell the outcomes apart:

| Code | Meaning |
|------|---------|
| 0 | Switched, or the world was already running |
| 1 | Any other error |
| 2 | The world can't start; nothing changed |
| 3 | Refused: players online, player count unreadable, or another switch running; nothing changed |
| 4 | The world didn't come up; the previous world is running again |
| 5 | The world didn't come up and neither did the previous world; nothing is running |

`world start` and `world restart` refuse while a different world is running, since both would use the same ports; use `world switch` instead.

### Chunk Statistics

```bash
# Chunks per dimension bucketed by play time (InhabitedTime), with sizes
minecraftctl world chunks <world-name>

# One dimension, as JSON
minecraftctl world chunks <world-name> --dimension nether --json
```

`world chunks` is read-only. It reads every region file in the dimension and groups chunks by how long players have spent near them (`0`, `<1m`, `1-5m`, `5-30m`, `30m-2h`, `2h-10h`, `>=10h`), showing each bucket's chunk count, share of chunks and on-disk size. Chunks that can't be read (corrupt, or LZ4-compressed) are counted as unreadable. Use it to judge how much space pruning rarely visited chunks would save.

### Prune Chunks

```bash
# Dry run (default): what would be pruned from the overworld
minecraftctl world prune <world-name>

# Lower threshold, protect a base (block box x1,z1,x2,z2), all dimensions
minecraftctl world prune <world-name> --max-inhabited 2m --keep -8000,0,-7000,1500 --dimension all

# Do it (world must be stopped; takes a restic backup first)
minecraftctl world prune <world-name> --apply
```

`world prune` deletes chunks players have spent less than `--max-inhabited` (default `5m`) in, so Minecraft regenerates them the next time someone goes there. Chunks overlapping `--keep-radius` blocks (default 256, `0` disables) around world spawn (overworld only, read from `level.dat`) or any `--keep` box are never pruned and are reported as protected. Unreadable chunks are never pruned.

Without `--apply` nothing changes: it prints, per dimension, chunks scanned, chunks that would be pruned, protected chunks, the space freed and how many region files would be deleted or rewritten (`--json` for machine output). With `--apply` it refuses unless `minecraft@<world>.service` is `inactive` or `failed` (`active`, `activating`, `deactivating`, `reloading`, or a `systemctl` error all refuse; on a machine with no `systemctl`, such as a Mac working on a local copy, it notes that on stderr and relies on the lock below). It then takes the world's `session.lock` (the same fcntl lock Minecraft holds while the world is open, so it refuses if a server has the world open) and holds it through planning, backup and rewriting so no server can open the world part way through. It backs up the world with restic (`--skip-backup` to skip; a failed backup aborts), then rewrites each region file with the kept chunks copied byte-for-byte into a compacted file (atomic rename, mode and owner kept), deletes region files left empty and `.mcc` files of pruned chunks, and removes the same chunks from the matching `entities/` and `poi/` files. Afterwards, re-render the map with `minecraftctl map build now <world-name> --force`, since tiles of pruned areas are stale.

### Build Maps

```bash
# Build all maps for a world immediately
minecraftctl map build now <world-name>

# Build a specific map
minecraftctl map build now <world-name> --map overworld

# Force rebuild
minecraftctl map build now <world-name> --force

# Re-render every range, skip the base map
minecraftctl map build now <world-name> --ranges-only

# Print what each map would render (full/ranges/skip) and why; renders nothing
minecraftctl map build now <world-name> --dry-run

# Build as a timer would: periodic skips daily and manual maps, daily skips manual ones
minecraftctl map build now <world-name> --schedule periodic
minecraftctl map build now <world-name> --schedule daily

# Check status of map build timer/service
minecraftctl map build status <world-name>

# Enable/disable automatic map builds
minecraftctl map build enable <world-name>
minecraftctl map build disable <world-name>
```

A build renders the whole map (ranges, then the base map) when a region file the map draws (inside its `crop`, or anywhere in its dimension without one) is newer than the last render's start time, `imageformat` changed, or `--force` is given. Otherwise it renders only the ranges that are new or changed in `map-config.yml` and skips the base map: each map's `manifest.json` keeps a hash of every range's render settings (`range_hashes`). Removed ranges keep their tiles. `--ranges-only` re-renders every range regardless, and fails before rendering anything if a map's `imageformat` changed (that needs a full rebuild).

Each map's `schedule` in `map-config.yml` (`periodic`, the default; `daily`; `manual`) decides which builds include it. `--schedule` names the trigger: `minecraft-map-build@.service` passes `--schedule periodic` (periodic maps only), `minecraft-map-build-daily@.service` passes `--schedule daily` (periodic and daily maps). Without `--schedule`, a build by hand includes periodic and daily maps. Manual maps build only with `--map <name>` or `--force`, which override every map's schedule. Manifest generation lists a manual map only when its viewer and tiles exist. A skipped map's reason is `schedule: daily` or `schedule: manual`. See `docs/map-build-config.rst`.

The map build timer runs while its world runs (it requires `minecraft@<world>.service`). `enable` only starts it right away if that world is already running, so enabling it for another world never starts a second server.

Changing `imageformat` re-renders the whole map, and once that full render succeeds the tiles in the old format are deleted. To tidy up by hand:

```bash
# Show stale tiles (not in the map's rendered format) and map dirs not in map-config.yml
minecraftctl map clean <world-name> --dry-run

# Remove them (one map only: stale tiles, no orphan dirs)
minecraftctl map clean <world-name>
minecraftctl map clean <world-name> overworld
```

The next map backup (`aws s3 sync --delete`) removes them from S3 too.

### Server Status

```bash
# Show version and active players, like the web UI (pings 127.0.0.1:25565)
minecraftctl status

# Ping a different host/port
minecraftctl status --host 10.0.0.5 --port 25566
```

Also prints the world that's running (from systemd; while a world is still loading it
says so rather than "not running") and the instance's public IP when running on EC2.

Use `--json` for machine-readable output. `instance` and `dns_record` have the same
shape as the control API's `/status`, and `details` is the raw server response, as
returned by the details API (`null` plus an `error` message if the server didn't
respond). `dns_record` values are always `null` because DNS isn't visible from the server.
`instance.active_world` is the world actually running (`null` if none), where the API's is
the `ActiveWorld` tag, i.e. the world picked to run.

```bash
minecraftctl status --json | jq '.details.players.online'
```

### RCON Commands

```bash
# Check server status
minecraftctl rcon status

# Send a command
minecraftctl rcon send "say Hello World"

# Execute commands from file
minecraftctl rcon exec commands.txt
```

### Server Console

```bash
# Interactive console on the instance: follows the running world's log and
# sends each line over RCON
sudo minecraftctl console

# From another machine, through an SSM port-forward to RCON (25575)
minecraftctl console --rcon-host 127.0.0.1 --rcon-password "$RCON_PASSWORD"

# Scripted: lines on stdin are sent one by one, replies go to stdout
printf 'list\nsay backup soon\n' | minecraftctl console
```

On the instance, `--via fifo` writes commands to the world's stdin instead
(`/run/minecraft/<world>.stdin`, from `minecraft@.socket`), as if typed at the server's
own console: no RCON password is needed, but the answers only show up in the log. The
default, `--via auto`, uses RCON and falls back to the FIFO on the instance when RCON
can't connect (a password mismatch, say). `--via rcon` never falls back.

Type commands as you would in the server console (a leading `/` is optional). `.help`
lists the console's own commands, and Ctrl-D, Ctrl-C or `.exit` leaves. `stop` asks for
confirmation, or `--yes` skips it; with piped input it's refused unless `--yes` is given.

On the instance it shows the last `--lines` (default 10) log lines and keeps following
them above the prompt (`--no-logs` turns this off). It also holds a shared lock on
`/run/minecraft-console.lock`, so autoshutdown leaves the server up while any console is
open, the same as for an SSH session. A remote console has no log and no autoshutdown
hold. A dropped RCON connection (a server restart) fails that one command, and the
next command reconnects. The failed command isn't resent.

### Off-box map builds

Per-world backups include a regular `map-config.yml` alongside `world/` when
present. Check the restored configuration before rendering older snapshots.
A restore to the original location can also replace that configuration.

For off-box change detection, `minecraftctl map input-hash default
--worlds-dir "$restored/srv/minecraft-server"` prints a SHA-256 digest over
the map config, relative paths and contents of Anvil and legacy region files
(including external chunks), and the level fields read by the CLI except
`LastPlayed`. It ignores player activity files and file mtimes. Compare the
builder image and render overrides separately. Run against a stable restore.

Use the pinned snapshot's restic `time` and an empty output directory.
The map manifest keeps the actual render time and a separate `snapshot_epoch`
for region comparisons. Older and live manifests fall back to render time.
Region timestamps alone cannot detect deleted regions or every config change.

```bash
minecraftctl map build now default --snapshot-time 2026-12-18T12:00:00Z \
  --worlds-dir "$restored/srv/minecraft-server" --maps-dir "$output"
minecraftctl map manifest default --worlds-dir "$restored/srv/minecraft-server" --maps-dir "$output"
minecraftctl map publish-plan "$output/default" --previous "$state/published.json" > "$state/next.json"
```

Omit `--previous` for a first publish. Keep plan files outside the output.
The JSON contains SHA-256 digests keyed by relative path, an `upload` list
and `upload_bytes`. Run only on validated, complete output. This command
never uploads or deletes files. Publish payloads before manifests and save
the new plan as the baseline for that directory only after success.

### Backups

```bash
# List the snapshots the retention policy would remove; removes nothing
minecraftctl backup prune --dry-run
```

`backup prune --dry-run` passes `--dry-run` to `restic forget --prune` and skips the integrity check that a real prune runs afterwards.

```bash
# Replace the restic repository password (as root, on the server)
sudo minecraftctl backup rotate-password            # asks first; --yes to skip
sudo minecraftctl backup rotate-password --dry-run  # print the steps only
```

`backup rotate-password` generates a password (32 random bytes, unpadded base64url), runs `restic key add` (the password goes through a 0600 temp file, never argv), then verifies with the new password: `restic key list` must mark the new key current and still list the old one, and `restic check` must pass. Only then does it copy `/etc/minecraft.env` (or `--env-file`) to `<env-file>.bak` (0600), rewrite just its `RESTIC_PASSWORD` line (atomically, keeping comments, order, quoting and mode), and `restic key remove` the old key. If verification fails, both keys stay, the env file isn't touched, and it prints how to remove the new key. It prints the new password once: copy it into `infra/<env>/terraform.tfvars` (`restic_password`) and the password manager by hand. Without a terminal it needs `--yes`. The manual runbook is [docs/rotate-restic-password.md](../docs/rotate-restic-password.md).

### Doctor

```bash
# Read-only checks: PASS / WARN / FAIL / SKIP per line
minecraftctl doctor

# Exit 1 on warnings too; or print JSON
minecraftctl doctor --strict
minecraftctl doctor --json
```

Checks: the config loads; the worlds dir exists and is owned by `minecraft` (uid 25565); each world has `world/level.dat`; the AMI's units (`autoshutdown.timer`, `minecraft-active.service`, `minecraft-world-watch.timer`, `minecraft-world-backup.timer`, `minecraft-world-prune.timer`) and each world's timers are enabled, and the backup and daily map-build timers (and the running world's periodic map-build timer) are active; RCON answers if a world is running; restic's settings are present and the repository answers within 30s; the uNmINeD binary is present. Exits 1 on any FAIL, 0 on warnings unless `--strict`. Without systemd (e.g. on a Mac) server-only checks warn or skip instead of failing. Run it as root on the server so restic runs as `minecraft`, like the backups do.

### JAR Management

```bash
# List installed JARs
minecraftctl jar list

# Download a JAR (with checksum verification)
minecraftctl jar download 1.21.11 --url https://piston-data.mojang.com/v1/objects/.../server.jar --sha256 <checksum>

# Download a JAR (checksum from checksums.txt if available)
minecraftctl jar download 1.21.11 --url https://piston-data.mojang.com/v1/objects/.../server.jar

# Verify a JAR's checksum
minecraftctl jar verify 1.21.11

# Show JAR details
minecraftctl jar info 1.21.11
```

**Note**: The `jar download` command:
- Downloads JARs to `/opt/minecraft/jars/` (or `MINECRAFT_JARS_DIR`)
- Verifies checksums against provided `--sha256` flag or `checksums.txt` file
- Updates `checksums.txt` after successful download
- Uses `sha256sum`-compatible format for checksums

## Map Configuration

Each world can have a `map-config.yml` file that defines how maps are rendered. See `docs/map-build-config.rst` in the parent project for details.

## Cross-Compilation

To build for Linux amd64 (for EC2 instances):

```bash
make build-linux-amd64
```

This creates `minecraftctl-linux-amd64` which can be copied to your Linux server:

```bash
# Copy to remote server
scp minecraftctl-linux-amd64 user@your-server:/tmp/

# On the server, install it
sudo install -m 755 /tmp/minecraftctl-linux-amd64 /usr/local/bin/minecraftctl
```

To build for multiple platforms:

```bash
make build-all
```

This creates binaries in the `dist/` directory for:
- Linux amd64
- macOS amd64
- macOS arm64

## Documentation

### Man Pages

Man pages are auto-generated from the command definitions. After installation with `INSTALL_MAN=1`, view them with:

```bash
man minecraftctl
man minecraftctl-world-create
man minecraftctl-map-build
```

To generate man pages locally:

```bash
make docs
man ./man/man1/minecraftctl.1
```

### Shell Completions

Shell completions are available for bash, zsh, and fish. Install with `INSTALL_COMPLETIONS=1` or generate locally:

```bash
make docs
```

This creates:
- `completions/minecraftctl.bash` - Bash completion
- `completions/minecraftctl.zsh` - Zsh completion
- `completions/minecraftctl.fish` - Fish completion

To manually install completions:

```bash
# Bash
sudo install -m 644 completions/minecraftctl.bash /etc/bash_completion.d/minecraftctl

# Zsh (add to fpath)
sudo install -m 644 completions/minecraftctl.zsh /usr/local/share/zsh/site-functions/_minecraftctl

# Fish
install -m 644 completions/minecraftctl.fish ~/.config/fish/completions/
```

## Development

```bash
# Build
make build

# Format code
make fmt

# Run linter
make lint

# Run tests
make test

# Generate man pages and completions
make docs

# Install man pages to system
sudo make install-man
```

## License

Same as parent project.

