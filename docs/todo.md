# TODO

Outstanding work, roughly in priority order. Details live in the linked plans.

## Now

- [x] **Confirm autoshutdown powers off after the last SSH logout**: Verified on test 2026-12-19 (`ami-02994fdebc7d71461`): the previous boot's journal ends with "No players - second check, shutting down now", about 9 minutes after logout.
- [ ] **Autoshutdown hard backstop**, layers 1–3, minus max uptime ([autoshutdown-review.md](plans/autoshutdown-review.md#deferred-hard-backstop-not-implemented)):
  - Declined 2026-12-17: `max-uptime.timer` (power off after N hours no matter what). Stuck jobs are handled with time limits (`TimeoutStartSec=`) on the job units instead.
  - [ ] Boot watchdog: power off if RCON isn't answering 30–45 min after boot
  - Hardening is done (2026-10-10). Known gaps: the `StartLimitBurst` limit counts manual and `world switch` starts too (a 6th start inside 10 min needs `systemctl reset-failed`), and a world that crashes 2+ min after each start still loops.
  - Open decision: whether the watchdog skips shutdown while someone is SSH'd in
- [ ] **Remove the legacy uid remaps** (`TODO`s in `mount-ebs.sh` and on `LegacyIDs` in `minecraftctl/pkg/backup/backup.go`):
  - [ ] `mount-ebs.sh`: ready to remove. Test and prod both booted on a 25565 AMI on 2026-10-12 and have no 996/997 files left. Keep it only if a volume might be restored from an EBS snapshot older than that.
  - [ ] `LegacyIDs`/`RemapOwners`: once no snapshot in either repo has files at 996/997 (prod's first all-25565 `all` snapshot is `9ba33f4c`, 2026-10-12; everything older still has them). Prune keeps a world's last snapshots however old they are, so check every snapshot (`restic ls --json <id>`), don't wait for rotation.
- [ ] **Uid drift fixes declined 2026-09-23**: shut down when `minecraft.env` can't be read. Revisit if an instance stays up again. (Fixing old owners at boot is now done for 996/997 by `mount-ebs.sh`; caddy's uid is still unpinned, covered by `configure-caddy.sh`'s recursive chown.)

- [ ] **Roll out the map-build lag fix on prod** ([plan](plans/map-build-lag.md)). The region-mtime skip and per-map `schedule` need the next AMI build. After prod boots on it:
  - [ ] Set `mushroom` to `schedule: daily` in `/srv/minecraft-server/default/map-config.yml`, and check with `minecraftctl map build now default --schedule periodic --dry-run`.
  - [ ] Enable `minecraft-map-build-daily@default.timer`. Prod's world was created before `world create` enabled it, so the daily maps would otherwise only build by hand.
  - [ ] Lower `chunkprocessors` from 4 to 1 or 2 in the same file (option 4).
  - [ ] Over the next sessions, compare "Can't keep up" warnings and map build times with the plan's baseline (77 warnings in session 1).
- [ ] **Job-aware autoshutdown** ([plan](plans/shutdown-after-jobs-plan.md)): skip shutdown while map builds and backups run, so "start the job and disconnect" works without a hand-written waiter. Then `map build now --upload` and build progress in `map build status`.
  - [x] Map work (#204, 2026-11-03): `autoshutdown.sh` skips while `minecraftctl map build now`/`map manifest` or `backup-maps.sh` runs, found by process name (`pgrep -af`), so builds count however they were started. Unlike the plan, it keeps the idle marker: an idle box powers off at the first check after the job ends. Verified on test 2026-12-19 (`ami-02994fdebc7d71461`).
  - [x] World backups (2026-12-17): `autoshutdown.sh` also skips while `minecraftctl backup create`/`prune`/`restore`/`rotate-password` or any `restic` process runs, idle marker kept the same way. This covers the stop-time backup too, which runs after the world leaves `running`. Verified on test 2026-12-19 (`ami-02994fdebc7d71461`), during a stop-time backup.
  - [x] Stuck jobs (2026-12-17): the map build/upload and backup/prune units now have time limits: build 6h, per-world upload and backup 3h, all-worlds upload and backup 4h, prune 3h. They're oneshot, which ignores `RuntimeMaxSec=`, so the limit is `TimeoutStartSec=`. `tests/job-units.bats` checks each one has a finite limit. Runs by hand outside a unit aren't capped. A max-uptime cap was rejected as the answer here. Verified on test 2026-12-19 (`ami-02994fdebc7d71461`): the limits are set on the live units (no job was left to hit one).
- [x] **Render only new or changed map ranges**: a build skips a map when `level.dat` is older than its manifest, so editing `map-config.yml` on an unchanged world does nothing unless you pass `--force`, which re-renders the whole map (old's overworld: ~58 min) to pick up a few small ranges (hit 2026-10-09 when the old/world.bak ranges were redone). Store a hash of each range (center, radius, zoom, options, format) in the map's `manifest.json`. On build, render ranges whose hash is new or changed even if the world hasn't changed, and skip the base map. Watch out: every range render rewrites `unmined.map.properties.js` with the range's bounds, which is why `buildMap` renders the base map last (`pkg/maps/build.go`). A ranges-only build has to save that file first and restore it afterwards, then re-apply the `maxZoom` patch. Maybe also add `map build now --ranges-only` as a manual escape hatch. Done: range hashes in `manifest.json`, ranges-only builds, `map build now --ranges-only`. Verified on test 2026-12-19 (`ami-02994fdebc7d71461`): an edited range rendered alone and the base map's properties file was unchanged. `--ranges-only` was checked with `--dry-run` only.

- [ ] **Finish checking the 2026-10-10 fixes**: the rest passed on test 2026-10-12, and prod has been on the same changes since then (`ami-0364c0b1da0d06f88`).
  - [x] A crash-looping world goes `failed` after 5 starts and autoshutdown then powers off: Verified on test 2026-12-19 (`ami-02994fdebc7d71461`): after logout, "No minecraft services running, shutting down now".
  - [x] Stop-backup lock timeout: Verified on test 2026-12-19 (`ami-02994fdebc7d71461`): with the lock held, the backup gave up after 1m and the stop finished in 64s.
  - [x] `create-world.sh` only chowns wrong-owner files: Verified on test 2026-12-19 (`ami-02994fdebc7d71461`): `default`'s first backup had 28 of 43 files unmodified.
  - Boot-backup contention: first boots on fresh root volumes (no timer stamps to catch up on) don't count: test was 54s to ready with 0 backups before ready, and prod's userspace took 1min 9s, including the remap. Re-measure on prod's first start of a later day.

- [ ] **Map render times in the UI**: `minecraftctl map manifest` sets each map's `last_rendered` to "now" every time it runs (`pkg/maps/manifest_builder.go`), while `last_rendered_epoch` is carried forward from the build, so the text field means "manifest written", not "rendered" (on 2026-11-03 the overworld said 06:01:30 but finished rendering at 05:50:54). Builds only read the epoch, so nothing breaks yet. Carry the previous `last_rendered` forward (empty for a map that has never been built) and make the world-level value the newest map's render time. Then check that the worlds lambda passes it through and show it in the UI (`WorldDetail.last_rendered` is declared in `minecraft-ui/libs/data/src/lib/types/worlds.ts` but never displayed). Decide between one time per map and one per world: builds skip unchanged maps, so they can differ a lot.

- [ ] **Review world log retention**: restic excludes `logs/` and `crash-reports/` for every world, so server logs only live on the data volume. (`old`'s history is already in the pre-rewrite sync at `s3://minecraft-backup-001/logs/`; nothing more to save there.) Decide how to keep logs going forward: include them in `backup create all`, or archive them separately.

- [ ] **Found while validating on test (2026-12-19)**:
  - [ ] `map build now` exits 0 when maps fail to build (`pkg/maps/build.go` logs and continues), so the unit reports success and uploads.
  - [ ] A jpeg -> webp switch that's interrupted leaves the old tiles behind: the retry no longer sees a format change. `map clean` removes them.
  - [ ] `InitRepository` (`pkg/backup/backup.go`) treats any `cat config` failure, such as a lock timeout, as a missing repo and runs `restic init`. It's refused, but the error misleads and the world's unit ends up `failed`.
  - [ ] The base AMI has uNmINeD 0.20.10-dev, not the pinned 0.20.11-dev. Rebuild the base AMI next time.

## Later

- [x] Per-world timers (`minecraft-world-backup@`, `minecraft-map-backup@`) are enabled by `world register` during cloud-init, after `timers.target` is reached, so on a replaced instance they stay inactive until the next boot (seen on test 2026-10-12). Start them as well as enabling them, or accept that the first boot only gets stop-time backups. The `enableWorldTimers` comment ("they'll start on their schedule") is wrong. Done: `world register`/`create` now `enable --now` the two backup timers (map-build stays enable-only); Verified on test 2026-12-19 (`ami-02994fdebc7d71461`).
- [ ] **`minecraftctl backup rotate-password`** ([plan](plans/minecraftctl-backup-password-rotation-plan.md)): not urgent. Built 2026-10-12. On test 2026-12-19 the rotation itself worked, but it replaced the `/etc/minecraft.env` symlink with a plain file, so the data volume kept the old password and the next instance's backups would fail. Make `writeAtomic` (`pkg/envfile/write.go`) resolve symlinks first. **Don't use it on prod until then.**
- [x] **Test gaps** ([test_plan.md](plans/test_plan.md), Phase 4): Cobra command tests, `maps.go` with uNmINeD mocked, RCON integration, UI E2E. Go coverage is 37%; target is 70%. Done (WIP, 2026-10-12): coverage 65.3% → 80.2%. UI E2E not covered (out of scope).
- [x] `map` JSON output: `TODO` at `minecraftctl/cmd/minecraftctl/map.go:343`. Done: `map config get --format json`. Verified on test 2026-12-19 (`ami-02994fdebc7d71461`).
- [x] Remove the `rebuild-map.sh` / `build-map-manifests.sh` wrappers: point `minecraft-map-build@.service` and `minecraft-override-rebuild.conf` at `minecraftctl` directly (minecraftctl already supports globs, `--non-blocking` and `--update-index`, so the wrappers add nothing), then drop their bats and shellcheck tests. This is the last item in the [migration plan](plans/minecraftctl-migration-plan.md). Done (2026-10-12): units call minecraftctl directly; Verified on test 2026-12-19 (`ami-02994fdebc7d71461`).
- [x] `minecraftctl doctor`, and `--dry-run` on more than `config sync` ([minecraftctl-plan.md](plans/minecraftctl-plan.md), Phase 7). Done: `minecraftctl doctor`; `--dry-run` on `backup prune`, `map build now`, `world create`. Verified on test 2026-12-19 (`ami-02994fdebc7d71461`).
- [x] `minecraftctl map clean` (Phase 10). Include tiles in a format the map no longer uses. Switching `imageformat` re-renders the whole map (`pkg/maps/build.go`) but leaves the old-format tiles behind, and `backup-maps.sh` only adds to S3, so they pile up in both places. On 2026-10-10 the jpeg -> webp switch for world.bak and world.bak-1.19.2 left 19,092 jpeg tiles (~200 MB), which were deleted by hand on the server and in `s3://minecraft-prod-maps/maps/<world>/`. Better: delete them in the format-change path of `buildMap`, and have the map upload drop them from S3 (`--delete` scoped to the map's `tiles/`, or an explicit `aws s3 rm` of the old extension). Done: `map clean <world> [map] [--dry-run]`; `buildMap` drops old-format tiles after a full render. S3 follows via backup-maps.sh's `sync --delete`. Verified on test 2026-12-19 (`ami-02994fdebc7d71461`), including S3.

## Big ideas

- [ ] **Off-box map builder** ([plan](plans/offbox-map-builder.md)): take map building out of the server AMI. A nightly Fargate Spot task restores the latest restic snapshot, renders with `minecraftctl map build`, and syncs to the maps bucket, skipping worlds with no new snapshot. This ends map-build lag and lightens the AMI and autoshutdown. The trade-off is no live map updates during play. First step: measure restore time.

- [ ] **`minecraftctl serve` API**: an API served from the game server itself. So far this is only one line in [minecraftctl-plan.md](plans/minecraftctl-plan.md) (Phase 10). It needs a design doc first: what it exposes, how it authenticates, and how it relates to the control lambda.
- [ ] **Self-bootstrapping `minecraftctl setup`** ([plan](plans/minecraftctl-setup-plan.md)): download the prebuilt CLI onto a fresh Linux box, run one command, and get a working server with autoshutdown (and optionally backups). Single machine only, no web UI or lambdas. Embed the unit files and scripts in the binary and have Packer call `setup`, so there's one install path. Autoshutdown's idle action becomes `poweroff` (EC2) or `stop` (home box/VPS). Wake-on-join comes later.
- [ ] **Create worlds from a UI**: pick a name, version, seed, difficulty and so on, then play it straight away. `minecraftctl` already has the building blocks (`jar download`, `world create --version --seed`). What's missing is a way to trigger them remotely: `minecraftctl serve`, or the same tag/watcher glue as [world switching](plans/world-switching-plan.md) phase 3.

## Housekeeping

- [ ] Delete `old` from test once you're happy with it on prod. Snapshots `b75cdcd0` (world) and `00ccb5fe` (all) are in `minecraft-prod-backups` (2026-09-24).

- [ ] Delete stale local branches. Five are gone. `replace-map-viewer` (5 commits) and `testing-backup` (16 commits) are still here, local-only and unmerged: decide whether to keep them or drop them.
- [ ] Pin the packer version in CI. check against the other versions in tool-versions too like terraform
