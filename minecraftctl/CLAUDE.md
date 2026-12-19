# minecraftctl CLI

Go CLI for managing Minecraft server worlds, maps, JARs, and RCON.

## Build

```bash
go build -o minecraftctl ./cmd/minecraftctl
```

## Test & Lint

```bash
go test ./...                    # Run all tests
go test -race ./...              # Run with race detection
go fmt ./...                     # Format code
go vet ./...                     # Static analysis
```

## Architecture

Uses [Cobra](https://github.com/spf13/cobra) for commands. Entry point: `cmd/minecraftctl/main.go`

### Commands

| Command | File | Description |
|---------|------|-------------|
| `world` | `cmd/minecraftctl/world.go`, `world_switch.go`, `world_chunks.go`, `world_prune.go` | list, info, create, register, upgrade, switch, chunks, prune, status, start, stop, restart, enable, disable, logs, backup |
| `map` | `cmd/minecraftctl/map.go`, `map_inputs.go`, `map_publish.go` | input-hash, publish-plan, build (now, status, start, stop, enable, disable, logs), preview, manifest, index, clean, config, backup |
| `jar` | `cmd/minecraftctl/jar.go` | list, download, verify, info |
| `status` | `cmd/minecraftctl/status.go` | Server status like the web UI: running world, version, active players, EC2 public IP |
| `rcon` | `cmd/minecraftctl/rcon.go` | status, send, exec |
| `console` | `cmd/minecraftctl/console.go` | Interactive console (`pkg/console`), `--via auto|rcon|fifo`; on the instance also follows the journal and holds `/run/minecraft-console.lock` (shared) so autoshutdown waits. Plan: `docs/plans/server-console.md` |
| `backup` | `cmd/minecraftctl/backup.go` | list, create, restore, prune, stats, check, rotate-password (restic-based backups; rotate-password is in `backup_rotate.go`) |
| `doctor` | `cmd/minecraftctl/doctor.go` | Read-only health checks (`pkg/doctor`): PASS/WARN/FAIL/SKIP per line; exit 1 on FAIL (or WARN with `--strict`); `--json` |

#### Service Management Commands

The CLI includes systemd service management commands for controlling Minecraft services:

**World service commands:**
- `world status|start|stop|restart|enable|disable <world>` - Control `minecraft@<world>.service`
- `world switch <world>` - Stop the running world and start another (`pkg/worlds/switch.go`); distinct exit codes per outcome. `start`/`restart` refuse while another world runs
- `world create <world> --version <v> [--dry-run]` - Create a world dir; `worlds.PlanCreateWorld` lists the steps (dirs, symlink, files, chown, timers from `worlds.WorldTimers`) and `--dry-run` prints them without running them
- `world chunks <world> [--dimension overworld|nether|end] [--json]` - Read-only: scan region files and bucket chunks by InhabitedTime (count, %, size), plus region count and unreadable chunks (`pkg/chunks`)
- `world prune <world> [--max-inhabited 5m] [--dimension overworld|nether|end|all] [--keep-radius 256] [--keep x1,z1,x2,z2] [--apply] [--skip-backup] [--json]` - Delete chunks with InhabitedTime under the threshold. Dry run unless `--apply`; protects chunks near spawn (`level.dat`) and in `--keep` boxes; unreadable chunks kept. `--apply` requires `minecraft@<world>` ActiveState exactly `inactive`/`failed` (`systemd.ActiveState`, fails closed; if `systemctl` isn't installed at all it proceeds on the lock alone with a stderr note), then holds the save's `session.lock` (`worlds.AcquireSessionLock`: fcntl F_SETLK like Java's FileChannel.tryLock, not flock; never written; nothing else in the process may open that file while held) through planning, backup and rewrite, runs a restic backup first, then `chunks.ApplyPlan` rewrites region/entities/poi files (planning in `pkg/chunks/prune.go` is pure; rewriting in `rewrite.go`)
- `world logs <world>` - View logs via journalctl (`-f` to follow, `-n` for lines)
- `world backup status|start|stop|enable|disable|logs <world>` - Control `minecraft-world-backup@<world>`

`world create`, `world register` and `doctor` use `worlds.WorldTimers`. With
`MC_MAP_BUILD_MODE` set in `/etc/minecraft-maps.env`, only the world backup
timer applies. Legacy hosts also enable the periodic map timer with the world
and start the daily map and map backup timers immediately.

**Map service commands:**
- `map input-hash <world>` fingerprints a restored world and its map configuration for change detection.
- `map publish-plan <output-directory> [--previous <plan>]` compares file hashes and prints a JSON upload plan without writing to S3.
- `map config cat|show <world>` - Print the raw `map-config.yml` (`config get` prints the parsed config with defaults applied)
- `map build now <world>` - Build maps immediately (`--dry-run`: print each map's full/ranges/skip plan and reason via `Builder.Plan`, no lock, no render). `--schedule periodic|daily` names the trigger; each map's `schedule` (`periodic` default, `daily`, `manual`) is filtered in `planMap` via `scheduleSkip`: periodic skips daily+manual, daily and unset skip manual; `--map`/`--force` override. Skipped maps' manifests are untouched
- `map build status|start|stop|enable|disable|logs <world>` - Control `minecraft-map-build@<world>` (status/stop/logs/enable/disable also cover `minecraft-map-build-daily@<world>`; start runs the periodic service; enable starts the daily timer, disable stops it)
- `map clean <world> [map] [--dry-run]` - Remove tiles not in each map's rendered format, plus map dirs not in `map-config.yml` (`pkg/maps/clean.go`). `build` does the tile part itself after a successful full render on an `imageformat` change
- `map backup status|start|stop|enable|disable|logs <world>` - Control `minecraft-map-backup@<world>`

**Backup commands (restic-based):**
- `backup list [tag]` - List available snapshots (optionally filter by world name)
- `backup create [world]` - Create backup (defaults to all worlds)
- `backup restore <snapshot> [--target <path>]` - Restore a snapshot
- `backup prune [--dry-run]` - Remove old snapshots per retention policy (`--dry-run` passes through to `restic forget --prune --dry-run` and skips the check)
- `backup stats` - Show repository statistics
- `backup check` - Verify repository integrity
- `backup rotate-password [--yes] [--dry-run]` - Replace the repo password (`pkg/backup/rotate.go`): key add → verify with the new password (key list + check) → `.bak` + rewrite `RESTIC_PASSWORD` (`envfile.SetKey`) → key remove old. Root only; old key is never removed unless the new one verified

### Packages

| Package | Purpose |
|---------|---------|
| `pkg/worlds` | World management, symlinks, systemd services; `AcquireSessionLock` (Minecraft's session.lock) |
| `pkg/jars` | JAR downloads, checksums |
| `pkg/maps` | Map building with uNmINeD |
| `pkg/rcon` | RCON client |
| `pkg/console` | Console session loop, `Sender` interface (`RconSender`, `FIFOSender` for `/run/minecraft/<world>.stdin`), journal tail, console lock |
| `pkg/status` | Server list ping (via go-mc) and EC2 metadata public IP |
| `pkg/config` | Global config via Viper |
| `pkg/nbt` | NBT level.dat reader |
| `pkg/chunks` | Anvil region (.mca/.mcc) reader: per-chunk InhabitedTime, size, timestamp; dimension dir lookup (`DimensionDir`/`RegionDir`, used by `pkg/maps`); InhabitedTime buckets; prune planning (`PlanRegion`/`PlanDimension`) and compacting region rewrites (`PruneRegionFile`/`ApplyPlan`). `chunkstest` writes synthetic regions for tests |
| `pkg/systemd` | Systemctl/journalctl wrapper functions |
| `pkg/backup` | Restic backup management (list, create, restore, prune, key rotation) |
| `pkg/doctor` | `doctor` checks; everything external goes through an injectable `Env` |

## Key Concepts

**World structure:** `/srv/minecraft-server/{world}/`
- `server.jar` - symlink to `/opt/minecraft/jars/minecraft_server_{version}.jar`
- `world/level.dat` - NBT file with world metadata (version, spawn, etc.)
- `map-config.yml` - per-world map rendering config

**Systemd services:** `minecraft@{world}.service` for each world

**Version tracking:** The JAR version comes from the `server.jar` symlink target filename, not the NBT level.dat (which is updated by Minecraft itself when the server runs).

## Maps System

**Maps vs Dimensions:** A "map" is a rendering configuration, not the same as a Minecraft dimension. You can have multiple maps for the same dimension (e.g., a surface map and a cave map both for the overworld, with different Y-level/rendering settings).

**Map config:** Each world has a `map-config.yml` defining its maps:
```yaml
defaults:
  zoomout: 6
  imageformat: webp
maps:
  - name: overworld      # Map name (used in URLs/paths)
    dimension: overworld # Minecraft dimension to render
    output_subdir: overworld
  - name: caves
    dimension: overworld # Same dimension, different settings
    options:
      topY: 64
```

**Output structure:** Maps are rendered to `/srv/minecraft-server/maps/` (symlinked from `/var/www/map/`):
```
maps/
├── world_manifest.json     # Aggregate of all worlds
├── index.html              # HTML index page
└── {world}/
    ├── manifest.json       # World metadata + list of maps
    ├── preview.png         # World preview (copied from overworld map)
    └── {map-name}/
        ├── manifest.json   # Map manifest
        ├── preview.png     # Map preview (64-block radius around spawn)
        └── [tile files]    # uNmINeD web render output
```

**Data flow:** CLI generates manifests → S3 backup → Lambda API enriches with URLs → UI displays

**Preview generation:** Uses uNmINeD to render a 64-block radius around spawn. World-level preview is copied from the first overworld map.
