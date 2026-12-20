# Off-box map builder and local map builds

Status **automatic trial enabled on test for default, live cutover pending** (2026-12-19).

The [host modes](../../infra/README.md#map-builds-on-the-game-host) are
implemented but not deployed. Both stacks still omit the mode. First boot
writes explicit choices to `/etc/minecraft-maps.env` on the root volume.
The CLI and systemd use that file to keep legacy map timers off across world
changes. World backups stay enabled.

Keep rendering out of play sessions. The [December lag investigation](map-build-lag.md)
found back-to-back map builds competing with Minecraft on a t3.medium. Ship the
existing lag fix while this work proceeds. Maps can wait until a session ends.
Avoid scheduled compute when nobody plays for weeks or months.

## One AMI, three modes

Set a validated `map_build_mode` on the Terraform `mc_stack` module. Use the
same value in each environment to provision the optional builder and configure
the host. Target `offbox` for AWS after testing. The future
[`minecraftctl setup`](minecraftctl-setup-plan.md) defaults to `disabled` on
standalone hosts and accepts `--map-build-mode shutdown` without AWS.

| Mode | Trigger | Inputs | Output |
| --- | --- | --- | --- |
| `offbox` | Game EC2 instance reaches `stopped` | Restic snapshot and optional S3 cache | S3 maps bucket, served by CloudFront |
| `shutdown` | Managed idle shutdown, after Minecraft stops | Local world and existing tiles | Local files, optional S3 upload |
| `disabled` | None | None | Leave existing maps alone |

Both builders use the same `minecraftctl map build` and `map manifest` logic.
Retire periodic live rendering. Keep uNmINeD, Caddy and map units installed in
the shared AMI for now. Bake them inactive and apply the selected mode at
provisioning. Reconcile existing units on upgrades and mode changes, including
world creation and switching so they cannot re-enable old build or upload
timers. Keep world backups independent. Only local builds need host-side map
locks, shutdown coordination and renderer health checks.

### Local serving

Caddy serves only the local map directory today. Default it off, including in
`shutdown` mode when publishing solely to S3. Allow explicit local serving in
`shutdown` mode for hosts that want it. A standalone host can also serve the
files with its own web server.

The shared AMI disables Caddy. For explicit modes, only
`shutdown` with `serve_local_maps = true` starts it, configures HTTPS when a
domain is present, opens web ingress and includes Caddy in health checks.

### Cache and publishing

The terrain replay below rules out incremental tile reuse for the first
rollout. Skip unchanged maps, render changed maps cleanly, and compare
content against a published file inventory to minimize uploads. Defer the
following cache design until incremental output passes that regression.

Keep one replaceable tar archive per world in a private S3 prefix outside
the published maps. Preserve mtimes, manifests, uNmINeD tile metadata CSVs
and `unmined.map.properties.js` for range renders. Start with ephemeral disk.
No EFS or persistent EBS. The review estimated about 44k files for `default`
and 156k across worlds. Repeated PUTs could cost more than compute.

Treat archives as disposable. Verify compatibility with the published
generation. Missing, stale or corrupt archives require a clean build.
A cache write failure should only affect the next build's performance.
Measure whether unchanged tile hashes and mtimes survive reuse. Use content
checks if needed. Equal size alone cannot prove equality.

Never run the current world-wide `sync --delete` on partial scratch output.
A failed restore or render must leave published maps untouched. Upload only
validated changes, defer cleanup until successful publication, and scope
deletions to confirmed obsolete files. Test interrupted uploads and retries.
Keep the existing S3 layout for the worlds Lambda and CloudFront.

### AWS resources

Create the builder module only for `offbox`. Start with 4 vCPU and 8 GB RAM,
size scratch space from measurements, and use the dedicated
[builder image](../../map-builder/README.md). It compiles the checked-out
CLI and shares the AMI renderer pin without installing game server services. Include ECR and image CI, ECS task and cluster, EventBridge, logs,
failure reporting and scoped IAM. Store the restic password in SSM SecureString.
Use a public subnet with a public task IP and no inbound access to avoid an
idle NAT gateway. Storage still incurs charges between sessions.

## Local shutdown workflow

On confirmed idle, stop Minecraft gracefully, finish the configured backup,
then render from the saved local world and optionally upload. Finally apply
the idle action, either power off or leave the host running with Minecraft
stopped. Keep the host awake during this sequence. Bound build and upload
time, report failures and continue shutdown. A restart request should cancel
the pending poweroff and stop rendering before gameplay resumes.

The idle check queues `minecraft-idle.service`. Its conflict and ordering
with `minecraft@.service` let systemd finish the stop-time backup before
running the local build. It updates the manifest and optionally uploads
without deleting remote files. A later idle check handles poweroff even
after failure or the six-hour timeout. Set `IDLE_ACTION=stop` to leave the
host up. Starting a world cancels the job. Local output is updated in place,
so cancellation can leave partial files.

Temporary systemd units on test verified backup ordering and restart
cancellation with stand-ins. Verify a real render and upload on the rebuilt
AMI before enabling this mode.

A direct EC2 stop from the web UI can bypass this flow. Catch up at the next
managed idle shutdown or via a manual build. Avoid long renders in the OS
poweroff path. Keep backup safeguards from the
[job-aware shutdown plan](shutdown-after-jobs-plan.md) in every mode.

## Rollout and verification

1. **Prove reuse first.** In AWS, restore two snapshots of `default` from
   different sessions. Render A, archive and unpack its output into fresh
   scratch, then render B over it. Compare B with a clean render, including
   tile contents, stale files and range metadata. Record restore and render
   times, world size, peak disk and RAM, changed tiles, upload requests,
   bytes, duration and estimated cost per run.
2. **Test off-box.** Add mode selection and run the builder manually against
   isolated test output. Exercise failed backups, overlapping sessions,
   duplicate events, cache loss and interrupted publication. Verify the UI
   still lists untouched worlds. Test disabled mode and Caddy opt-in rules.
3. **Test local shutdown.** Cover both idle actions, restart during rendering,
   timeouts and local-only use without AWS. Verify new and existing worlds
   respect the selected mode. Integrate standalone installation with setup.
4. **Cut over test, then prod.** Stop old writers before enabling the new
   trigger. Verify a real stop, publication and a no-change run. Check that
   Caddy stays inactive and ports 80/443 are closed when local serving is off.
   Roll back by disabling the new writer before restoring the previous one.
   Keep a single AMI. Revisit optional package installation only if worthwhile.

### Documentation checklist for cutover

Update each guide when its environment switches writers. Keep the timer
instructions available for hosts still using the legacy configuration.

- [ ] [Map configuration](../map-build-config.rst) — distinguish map schedules from the trigger used in each mode.
- [ ] [Moving worlds](../moving-worlds.md) — explain how to request and verify the first render and upload after a move.
- [ ] [Production debugging](../../.claude/skills/prod-debug/SKILL.md) — point operators to the active publisher's logs and retry procedure.
- [ ] [TODO](../todo.md) — reassess `map build now --upload` separately from progress reporting now that shutdown can upload.
- [ ] [Project overview](../../README.md) — update the off-box output destination once the builder supports live publication.
- [ ] [Infrastructure guide](../../infra/README.md) — document how to select the live publisher and retire completed migration steps.

## First reuse experiment (2026-12-18)

Ran [map-reuse.py](../../scripts/map-reuse.py) on the test t3.small with
Minecraft stopped, using the installed CLI and the same current test config
for both restores. SSM command `2ca9d716-deb6-4c2d-a08b-28df4cb824f9`.
To repeat on Linux with GNU tar, restic credentials and a trusted local
config, run as an unprivileged user with sufficient scratch space.

```sh
python3 scripts/map-reuse.py 430cb20b 400f61d7 /srv/minecraft-server/default/map-config.yml --scratch /var/tmp
```

The script restores test `default` snapshots into separate directories, checks
the archive round trip including nanosecond mtimes, substitutes A's snapshot
time in the scratch manifests, and compares cached B with clean B. It removes
scratch on exit and never publishes. Snapshot IDs depend on retention.

| Measurement | Result |
| --- | --- |
| Restore A and B | 16.557 MiB and 1.0 s each |
| Clean A / cached B / clean B builds | 404.4 / 199.6 / 410.9 s |
| Manifest generation | 5.1–5.2 s per build |
| Local tar creation / extraction | 0.3 / 0.6 s |
| Largest sampled scratch usage / systemd peak memory | 469 MiB / 1.3G |
| A to cached B | 26 new or changed files, 456,009 bytes, no deletions |
| Cached B vs clean B | Zero tile or map properties differences, 54 metadata CSV differences, 5 other differences |

**Partial result.** The comparison exited nonzero for metadata differences.
No tile bytes changed from A to B. Nether and End had no region data.
This shows reuse for visually unchanged terrain. It cannot establish that
changed tiles are invalidated correctly. Of the files with unchanged bytes,
4,145 acquired new mtimes. Compare content for publishing. The file delta
excludes archive transfers. No S3 upload duration or cost was measured.

## Terrain replay (2026-12-18)

Repeat from the repository root with the same prerequisites, then run again
with `--force-cache`. The fixture uses a single overworld with a spawn range.

```sh
python3 scripts/map-reuse.py 430cb20b 400f61d7 scripts/map-reuse.yml --scratch /var/tmp --terrain 560 160
```

The benchmark clears location and timestamp entries for 49 chunks in the
scratch copy of B's Anvil header. It restores the header after comparing B,
unpacks the refreshed tar and compares again with another clean render.
This simulates removal and return of terrain, not ordinary block edits.

| Test instance run | Changed tiles vs A | Tile mismatches vs clean B | Mismatches after restoring chunks |
| --- | ---: | ---: | ---: |
| Incremental `2a2c392c-77c5-4080-90f7-5aa9968aad83` | 5 | 5 | 0 |
| Forced `5d56e88c-bdf1-4560-8926-bb3ca6def38e` | 9 | 0 | 0 |

Both runs returned nonzero. Eight CSVs differed in each comparison even
after sorting rows. Sampled rows had matching tile coordinates but different
hash fields, including on forced renders with identical tile bytes. The
underlying cause remains unknown. Map properties matched. The remaining
differences in this smaller fixture were the map, world and aggregate JSON
manifests. The original run's five other files were not retained.

Use clean output for changed maps in the first deployment. A forced render
matched here but could leave obsolete files in a populated directory.
Test ordinary edits and entire region deletions before reconsidering
incremental rendering. Still measure isolated uploads and larger worlds.

## Container smoke test

The manual builder accepts one world and a pinned snapshot ID. It renders
all eligible maps into fresh scratch and can export locally or publish under
a separate test prefix. The local offline test on ARM used native ARM builds
of restic and minecraftctl alongside the AMD64 renderer because QEMU crashed
the image's Go binaries. The [smoke workflow](../../.github/workflows/map-builder.yml)
exercises the unmodified AMD64 image on a native runner. The following test also ran the actual AMD64 image on Fargate.

## Manual Fargate test (2026-12-19)

The [test module](../../infra/test/map_builder.tf) provisions an on-demand
4 vCPU / 8 GiB Fargate Spot task in us-east-2. The task role can write only
restic locks and the isolated `map-builder-test/` prefix. No ECS service
or EventBridge trigger was active for this manual trial. The existing game server still owns live
publication. Use the [test helper](../../map-builder/README.md#manual-fargate-test)
to reproduce and verify a run.

The retained per-world snapshots lacked map config, so the builder selected
`default/world` and `default/map-config.yml` from test snapshot `ef455941`
tagged `all`. Restic restored 16.558 MiB from an 11.681 GiB backup. The
first task failed in uNmINeD's JPEG encoder before any uploads. Retrying with
`--webp` in scratch succeeded. Resolve JPEG compatibility or migrate affected
configs before automatic rollout.

The first WebP task (`5dfc585bf0e84375a4c5b52a2ea2cba0`) ran for 250 s
from ECS start to stop. The world inventory contained 24,692 files totaling
31,642,431 bytes. The overworld, caves and caves-deep maps each had 8,192
tiles. The S3 listing matched the inventory. Both indexes, per-map manifests,
previews and one sample tile hash per map passed verification. The inventory
excludes root indexes and state writes.

A second clean build of the same snapshot and image
(`043b6cd2d99e48a3992114b7294b16b2`) took 178 s. The published world
inventory again matched S3 with no extra objects. The content comparison
selected 58 files (1,570,187 bytes), comprising 54 CSVs and four JSON
files. None of the 24,576 tiles required upload. CSV differences therefore
occur even across clean runs. This test exercised upload selection only.
The task still did a full render, so skip unchanged inputs before launching
or rendering in the automated workflow.

## Automatic trial (2026-12-19)

The [automatic test workflow](../../map-builder/README.md#automatic-trial)
is enabled on the test instance only. EventBridge starts Step Functions on
the EC2 stopped event. A Standard workflow waits for ECS to finish and
bounds task time and retries. The test scope is `default` only, under
`map-builder-test/automatic/`. Existing timers still publish the UI maps.

The first workflow selected the newest per-world snapshot `0c72e79c`.
Its backup predates the CLI change, so test explicitly pinned the config
from `ef455941` and used WebP. A competing task set the pending flag on
the active owner's record and exited. The owner published 24,692 files,
noticed the rescan request, skipped the already checked ID and released
the lock. Both executions succeeded. S3 verification found no missing or
extra objects and validated the indexes and sampled hashes.

Before live cutover, deploy the new backup CLI and verify config inclusion,
remove the test fallback, validate formats and larger worlds, and test
the shared AMI with explicit host modes. Current input checks operate per world.

A real idle shutdown then produced snapshot `4877e936` and an EC2 stopped
event. EventBridge launched the workflow without a manual invocation.
Task `b223b2450c7b4d04b37c55c2336b19d1` restored the new 16.557 MiB
snapshot and found unchanged render inputs. The checked ID advanced to
`4877e936`, the rendered ID stayed at `0c72e79c`, and no maps were rendered
or uploaded. The workflow succeeded, the owner record was clear and both
the game server and builder were stopped.

## Pre-cutover verification (2026-12-19)

The offline container test restored a synthetic world from Restic, rendered
and exported it, then ran the two local shutdown CLI commands. The generated
index listed the automatic map and omitted the unrendered manual map.
The ARM host used native Go tools with the pinned x86 renderer under QEMU.

Regression tests cover an interrupted index upload, a failed manifest write,
missing and failed worlds alongside a healthy world, and a newer snapshot
arriving during a failed pass. Only matching build settings and world sets
can share a rescan. An incompatible task waits for ownership, consuming part
of its four-hour task timeout. These concurrency checks use simulated storage
and task state.

Before switching writers, exercise overlapping configurations with the new
image on test. Verify a real managed idle stop, restart during rendering and
Caddy behavior on the rebuilt AMI. The offline test does not exercise systemd,
IAM or concurrent S3 writes.
