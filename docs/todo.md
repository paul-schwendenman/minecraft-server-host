# TODO

Outstanding work, roughly in priority order. Details live in the linked plans.

## Now

- [ ] **Autoshutdown hard backstop**, layers 1–3, minus max uptime ([autoshutdown-review.md](plans/autoshutdown-review.md#deferred-hard-backstop-not-implemented)):
  - Declined 2026-12-17: `max-uptime.timer` (power off after N hours no matter what). Stuck jobs are handled with time limits (`TimeoutStartSec=`) on the job units instead.
  - [ ] Boot watchdog: power off if RCON isn't answering 30–45 min after boot
  - Hardening is done (2026-10-10). Known gaps: the `StartLimitBurst` limit counts manual and `world switch` starts too (a 6th start inside 10 min needs `systemctl reset-failed`), and a world that crashes 2+ min after each start still loops.
  - Open decision: whether the watchdog skips shutdown while someone is SSH'd in
- [ ] **Remove the legacy uid remap on restore** (`LegacyIDs`/`RemapOwners` in `minecraftctl/pkg/backup/backup.go`), once no snapshot in either repo has files at 996/997 (prod's first all-25565 `all` snapshot is `9ba33f4c`, 2026-10-12; everything older still has them). Prune keeps a world's last snapshots however old they are, so check every snapshot (`restic ls --json <id>`), don't wait for rotation.
- [ ] **Uid drift fixes declined 2026-09-23**: shut down when `minecraft.env` can't be read. Revisit if an instance stays up again. (The 996/997 files were re-owned at boot by `mount-ebs.sh`, since removed; caddy's uid is still unpinned, covered by `configure-caddy.sh`'s recursive chown.)

- [ ] **Roll out the map-build lag fix on prod** ([plan](plans/map-build-lag.md)). The region-mtime skip and per-map `schedule` need the next AMI build. After prod boots on it:
  - [ ] Set `mushroom` to `schedule: daily` in `/srv/minecraft-server/default/map-config.yml`, and check with `minecraftctl map build now default --schedule periodic --dry-run`.
  - [ ] Enable `minecraft-map-build-daily@default.timer`. Prod's world was created before `world create` enabled it, so the daily maps would otherwise only build by hand.
  - [ ] Lower `chunkprocessors` from 4 to 1 or 2 in the same file (option 4).
  - [ ] Over the next sessions, compare "Can't keep up" warnings and map build times with the plan's baseline (77 warnings in session 1).
- [ ] **Map build upload and progress** ([plan](plans/shutdown-after-jobs-plan.md)): what's left of job-aware autoshutdown. Add `map build now --upload`, and show build progress in `map build status`.

- [ ] **Re-measure boot-backup contention** on prod's first start of a later day. First boots on fresh root volumes (no timer stamps to catch up on) don't count: test was 54s to ready with 0 backups before ready, and prod's userspace took 1min 9s, including the uid remap (since removed).

- [ ] **Map render times in the UI**: `minecraftctl map manifest` sets each map's `last_rendered` to "now" every time it runs (`pkg/maps/manifest_builder.go`), while `last_rendered_epoch` is carried forward from the build, so the text field means "manifest written", not "rendered" (on 2026-11-03 the overworld said 06:01:30 but finished rendering at 05:50:54). Builds only read the epoch, so nothing breaks yet. Carry the previous `last_rendered` forward (empty for a map that has never been built) and make the world-level value the newest map's render time. Then check that the worlds lambda passes it through and show it in the UI (`WorldDetail.last_rendered` is declared in `minecraft-ui/libs/data/src/lib/types/worlds.ts` but never displayed). Decide between one time per map and one per world: builds skip unchanged maps, so they can differ a lot.

- [ ] **Review world log retention**: restic excludes `logs/` and `crash-reports/` for every world, so server logs only live on the data volume. (`old`'s history is already in the pre-rewrite sync at `s3://minecraft-backup-001/logs/`; nothing more to save there.) Decide how to keep logs going forward: include them in `backup create all`, or archive them separately.

- [ ] **Verify the 2026-12-18 fixes on test** (needs the branch on the test instance):
  - [ ] `map build now` with one failing map: the others still build, it exits 1 naming the failed one, and the unit skips the manifests and upload. A nether or end with no region data yet is skipped, not failed.
  - [ ] An `imageformat` switch killed partway: the `.format-change` marker makes the next build a forced full render, which then removes the old tiles.
  - [ ] First boot without the uid remap in `mount-ebs.sh`.

- [ ] **Rebuild the base AMI**: it has uNmINeD 0.20.10-dev, not the pinned 0.20.11-dev.

## Later

- [ ] **Verify `minecraftctl backup rotate-password` on test** ([plan](plans/minecraftctl-backup-password-rotation-plan.md)): not urgent. Built 2026-10-12. On test 2026-12-19 the rotation itself worked, but it replaced the `/etc/minecraft.env` symlink with a plain file, so the data volume kept the old password and the next instance's backups would fail. Fixed 2026-12-18: `SetKey` (`pkg/envfile/write.go`) follows symlinks. **Don't use it on prod until a rotation with the fix is verified on test.**

## Big ideas

- [ ] **Off-box map builder** ([plan](plans/offbox-map-builder.md)). Use one AMI with Terraform modes `offbox`, `shutdown` and `disabled`. Run Fargate Spot after EC2 stops on AWS, or render locally after Minecraft stops during idle shutdown. Enable Caddy only for local serving. Stop-triggered Fargate Spot trial enabled for test default with isolated output. Deploy config-inclusive backups, address JPEG compatibility and validate larger worlds before live cutover.

- [ ] **`minecraftctl serve` API**: an API served from the game server itself. So far this is only one line in [minecraftctl-plan.md](plans/minecraftctl-plan.md) (Phase 10). It needs a design doc first: what it exposes, how it authenticates, and how it relates to the control lambda.
- [ ] **Self-bootstrapping `minecraftctl setup`** ([plan](plans/minecraftctl-setup-plan.md)): download the prebuilt CLI onto a fresh Linux box, run one command, and get a working server with autoshutdown (and optionally backups). Single machine only, no web UI or lambdas. Embed the unit files and scripts in the binary and have Packer call `setup`, so there's one install path. Autoshutdown's idle action becomes `poweroff` (EC2) or `stop` (home box/VPS). Wake-on-join comes later.
- [ ] **Create worlds from a UI**: pick a name, version, seed, difficulty and so on, then play it straight away. `minecraftctl` already has the building blocks (`jar download`, `world create --version --seed`). What's missing is a way to trigger them remotely: `minecraftctl serve`, or the same tag/watcher glue as [world switching](plans/world-switching-plan.md) phase 3.

## Housekeeping

- [ ] Delete `old` from test once you're happy with it on prod. Snapshots `b75cdcd0` (world) and `00ccb5fe` (all) are in `minecraft-prod-backups` (2026-09-24).

- [ ] Delete stale local branches. Five are gone. `replace-map-viewer` (5 commits) and `testing-backup` (16 commits) are still here, local-only and unmerged: decide whether to keep them or drop them.
- [ ] Pin the packer version in CI. check against the other versions in tool-versions too like terraform
