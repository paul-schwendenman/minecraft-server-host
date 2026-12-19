# Lag while playing: map builds running back to back

Found 2026-12-17 on prod (`i-0fd88c1dcadc4126b`, t3.medium: 2 vCPU / 4 GB, unlimited credits, AMI `ami-0f9f736071187dc6d`, Minecraft 26.4). Status: **on prod since 2026-12-19**, to be checked over real play sessions. Options 1 (region-based no-op check) and 2 (per-map schedule) were chosen and built on 2026-12-17; the check is a `docs/todo.md` item. This records the evidence in case the journal is lost, plus the options.

## Symptom

Two players (`whatsdoom`, `justforkicks2423`) riding horses on `default` saw a lot of `Can't keep up! Is the server overloaded?` warnings.

## Evidence

Times are UTC, with EST in brackets. Session 1 was boot `-2`, 02:00–04:06 (21:00–23:06). Session 2 was boot `-1`, 04:14–05:21 (23:14–00:21).

### CloudWatch

- `CPUUtilization` averaged 93–100% from 02:05 to 03:15 (21:05–22:15), and again from 03:30 to 03:50 (22:30–22:50).
- `CPUCreditBalance` was 0 the whole time. `CPUSurplusCreditBalance` reached about 158 by 04:05. In unlimited mode, that means the CPU wasn't throttled, but the surplus is billed.

### "Can't keep up" warnings per 10 minutes

| Window (UTC) | Warnings | Total lag | Running at the time |
|---|---|---|---|
| 02:00 | 5 | 14.7s | Catch-up backups at boot (5 worlds, map backups, weekly full backup) and map build #1 |
| 02:10 | 3 | 22.1s | Same. Includes a 12.1s spike at 02:11:07, while the weekly full backup was finishing |
| 02:20 | 6 | 57.2s | Map build #2 |
| 02:30 | 7 | 19.3s | Map builds #2 and #3 |
| 02:40 | 21 | 78.5s | Map build #3 |
| 02:50 | 19 | 68.4s | Map builds #3 and #4 |
| 03:00 | 8 | 18.0s | Map build #4 |
| 03:30–03:50 | 8 | 16.3s | Map builds #6 and #7 |
| 04:30 (session 2) | 5 | 11.3s | Map build (4 min) |

Session 1 had 77 warnings in total, and session 2 had 5.

### Map builds (`minecraft-map-build@default`), session 1

| Start | Wall clock | CPU time | Peak memory |
|---|---|---|---|
| 02:05:31 | 11m37s | 14m41s | 952M |
| 02:20:42 | 15m38s | 18m59s | 947M |
| 02:36:20 | 21m10s | 21m19s | 987M |
| 02:57:30 | 16m46s | 19m49s | 924M |
| 03:14:16 | 3m28s | 4m35s | 677M |
| 03:29:32 | 17m59s | 20m27s | 935M |
| 03:47:30 | 6m10s | 5m46s | 805M |
| 04:02:37 | 2m37s | 4m15s | 609M |

- Builds #2 to #5, and #6 into #7, started the instant the previous one finished. Each build was as long as, or longer than, `OnUnitActiveSec=15min`, so the timer was always due again. From 02:20 to 03:17 a build was running the whole time, which lines up with the CPU being pinned.
- Every run logged `rendering the whole map ... reason="world changed since last render"` for overworld, mushroom, nether and nether-roof. That line is misleading. `plan.go` (`Plan`) compares only `level.dat`'s mtime with the last render. The server rewrites `level.dat` on every save, including the `save-all` that `minecraft-map-build@.service` sends just before each build, so the check *always* says "changed", even with nobody online. All it decides is to hand the whole map area to unmined, without `--force`. unmined then redraws only the region files that changed (512×512 blocks each), so the render really is incremental.
- What makes it slow is *which* regions change. The server resaves every region with loaded chunks on each autosave (entities and tick data), whether or not any blocks changed. The base at ≈ -7510, 670 sits inside the `mushroom` map (`--zoomin 4`, `--area=b((-8192,0),(-6656,1024))`). At zoom-in 4, each block is 16×16 pixels, so one changed region means about 8192×8192 pixels, or 1,000+ tiles, plus the zoom levels above it. Riding into new terrain also creates new regions for the overworld render.
- So `mushroom` is most of the cost: 9–17 minutes per run. The overworld took 2–7 minutes, and the nether maps took seconds. Session 2 confirms it. Both players were away from the base the whole time, so the base regions weren't loaded and weren't resaved. Builds dropped from 7 minutes to 45 seconds, and there were only 5 warnings.
- Every render ran with `--chunkprocessors 4` on 2 vCPUs. The value comes from the map config, overriding the code default of 2.
- `Nice=10`, `CPUWeight=20` and `IOWeight=20` didn't keep the server ticking. A tick spike needs CPU straight away, while chunk generation for two people on horses also uses its own worker threads.
- Session 2 builds were shorter (7m, 4m, 2.5m, 1m, 45s) and the warnings mostly stopped, which shows the server copes when no build is running.
- Each build also sends `say Saving world before map build...` and `save-all`. With `sync-chunk-writes=true`, that's a further stall every 15 minutes.

### Boot catch-up backups, session 1

From 02:02 to 02:11, `minecraft-world-backup@` ran for all 5 worlds, plus `minecraft-map-backup@` for 5 worlds and `minecraft-world-backup.service` (the weekly full backup). Both players joined at 02:02–02:03, during this stretch. The lag spikes were 2.4s, 6.3s, 12.1s and 7.9s. A manual `minecraftctl backup create all` was also started at 02:16 (`backup-all-manual.service`). The `RandomizedDelaySec=10min` from [boot-backup-contention.md](boot-backup-contention.md) spreads these jobs over 10 minutes, but they still overlap with play.

### Unmined chunk read errors

Build #2 logged 76 lines like `(ChunkProcessor) Chunk load error at cc(-467; 44), InvalidDataException: Invalid chunk length ...`. They were around chunks (-495…-465, 37…63), or blocks ≈ (-7900…-7440, 590…1010), which is the mushroom area next to the base at ≈ -7510, 670. The most likely cause is unmined reading region files while the server is still writing them: `save-all` doesn't stop autosave. It's probably not damage to the world, but that's unconfirmed.

### Server settings

- JVM: `-Xms1536M -Xmx1536M`. The instance has 3.8 GB of RAM and no swap. A map build peaks at about 1 GB.
- `default/server.properties`: `view-distance=10`, `simulation-distance=10`, `sync-chunk-writes=true`, `max-tick-time=60000`.

## Cause

The periodic map build runs every 15 minutes with 4 worker threads while players are online, and redraws every changed region, including the high-zoom `mushroom` regions around the base. Each run takes 11–21 minutes, so they run back to back and leave the game too little of the 2 vCPUs. Boot catch-up backups add a second, shorter burst of contention in the first 10 minutes. The build also never skips: its "changed" check reads `level.dat`, which its own `save-all` rewrites, so every timer firing starts unmined.

## Options

The first two options are the main fix: make a build cheap when nothing relevant has changed, and decide per map how often it runs. The rest reduce the cost of whatever does run.

1. **Make the build a no-op when nothing has changed (recommended).** The planner should skip a map without starting unmined when nothing it draws has changed.
   - **Check region files, not `level.dat`.** For each map, list the `r.X.Z.mca` files in its dimension's region folder (`findRegionDir` in `dimension.go` already resolves this), keep the ones that overlap the map's `crop` (region = floor(block / 512)), and compare their mtimes with the manifest's `LastRenderedEpoch`. If none is newer, the plan is `skip` with "no region changed". This is a few dozen `stat` calls, and it fixes the self-inflicted `save-all` problem described above.
   - **What it gets us:** the nether, nether-roof and end maps skip unless someone was in that dimension. `mushroom` skips unless someone was near the base, which was the whole of session 2. An idle server, or one that's only just started, does nothing.
   - **Its limit:** a region the player is in still counts as changed on every autosave, so a session at home still redraws the base regions. Since 1.17, mobs are stored in `entities/`, not `region/`, so mob movement alone doesn't touch region files. But block changes (crops, furnaces, hoppers) do, and so may tick data. Before relying on this, measure how many region files change during a session at the base.
   - **Finer, if needed:** each `.mca` file starts with a per-chunk timestamp table (bytes 4096–8191). Reading it gives per-chunk last-save times, so we could limit the check to the chunks inside a small `area`. It can't tell a block change from tick data either.
2. **Give each map its own schedule.** There's no way to do this today: every map in a world's map config runs on the same timer. Add a per-map field, e.g. `schedule: periodic | daily | manual` (default `periodic`), and have the periodic build skip non-`periodic` maps with the reason "schedule: daily". Then `mushroom` can be `daily`, and redraw only from `minecraft-map-build-daily@.timer`, at stop time, or by hand.
3. **Don't build while players are online.** Before rendering, check the player count over RCON, the same check `autoshutdown.sh` uses, and skip the run if anyone is on. Then build when the server goes idle, or at stop time. Autoshutdown already waits for running map builds (PR #204), so the instance stays up until the build finishes. The daily fallback timer (`minecraft-map-build-daily@.timer`) still covers the case where the server is never idle.
4. **Fewer threads and a slower cadence.** Use `chunkprocessors: 1` in the prod map config, and raise `OnUnitActiveSec` to something like 60 minutes. This is cheap, and worth doing even with options 1–3 in place.
5. **Use `save-off` / `save-on` around the read**, instead of only `save-all`, so unmined doesn't read half-written region files. This should clear the chunk read errors. Keep the window short.
6. **Make the `mushroom` map cheaper per run.** unmined already redraws only changed regions, so what matters is the cost per region. Drop to `--zoomin 3` (about ¼ the pixels), or shrink its `area` to just the base.
7. **Delay boot catch-up backups until players are idle**, or give them a longer `RandomizedDelaySec`. This follows up [boot-backup-contention.md](boot-backup-contention.md).
8. **A bigger instance** (e.g. a 4-vCPU t3.xlarge or c-class). Leave this until after options 1–4, because the evidence points at contention rather than the game's own load.

## Implementation notes (for options 1 and 2)

- **Record the render's start time, not its end.** `build.go:264` sets `LastRenderedEpoch` from `time.Now()` *after* the base render. With a region-mtime check, a region saved during a 10–20 min render would have an mtime older than `LastRenderedEpoch`, so it would be skipped forever, until something else touches it. Take the timestamp before the first `runUnmined` call (or before `save-all`) and store that. Keep the field name and JSON key, so existing manifests still work.
- **Where things are:**
  - `decideMap` in `plan.go` is pure: it takes `planInput` and does no IO, and `plan_test.go` covers it. Add a `latestRegionMtime int64` to `planInput`, worked out in `planMap` (which does the IO), and keep `decideMap` pure.
  - `findRegionDir` is in `dimension.go`. `areaBounds` and `cropArea` in `build.go` already turn a `crop` into region-aligned bounds and the `--area=b((x1,z1),(x2,z2))` argument (`crop_test.go`).
- **The map config has no `area` field.** The `--area=b(...)` argument unmined gets is generated from the map's `crop` (`center` + `radius`), so the region check uses `crop`. Earlier drafts of this doc said `area`.
  - `minecraftctl map build now --dry-run` prints the plan, so the new skip reason is easy to check on test.
- **A map with no `crop`** covers the whole dimension, so check every `.mca` file in that dimension's region folder. That's still cheap: prod `default` has a few hundred files at most.
- **Schedule field:**
  - `config.go`: `MapDefinition`, plus validation. Allowed values: `periodic` (the default), `daily`, `manual`.
  - Document it in `docs/map-build-config.rst`.
  - The build has to know which trigger it is. Add `--schedule periodic|daily` to `map build now`, and give `minecraft-map-build-daily@.timer` its own service instance or an environment variable. Today both timers run the same `minecraft-map-build@.service`.
  - Changing the units means changing the Packer files, which only take effect with the next AMI build.
  - `manual` maps build only with `--map <name>` or `--force`.
- **Live config:** `/srv/minecraft-server/default/map-config.yml` on prod sets `chunkprocessors: 4`, overriding the code default of 2.

## Open questions

- ~~**How many region files change during a session at the base?**~~ Answered 2026-12-17 with `restic diff --metadata` on prod `default` snapshots:
  - Session 1 (`ca01750c` 21:16 EST → `1108d7c9` 23:05, partly at the base): 66 overworld region files, 49 changed and 17 new. That includes all 6 `mushroom` regions (x -16…-14, z 0…1). No nether or end region changed.
  - Session 2 (`1108d7c9` → `5f7aa667` 00:20, away from the base): 40 overworld region files, 27 changed and 13 new, none inside `mushroom`.
  - No region file had a metadata-only (`U`) change: every one listed had new content.
  - So option 1 skips `mushroom` and the nether/end maps on an away session, but a session at the base still redraws all of `mushroom`. That is why `mushroom` also needs `schedule: daily` (option 2).
- **How unmined decides what "changed" means.** `--force` is documented only as "Update all regions, not just the changed ones" (`docs/unmined-cli/web-render.txt`). It probably compares region mtimes with its own output, but that's unconfirmed. Option 1 doesn't depend on it.
- **The chunk read errors near the base (76 in build #2).** Do they go away with `save-off` (option 5), or do they point at real corruption? Running `minecraftctl`/unmined with `-c` on a restored backup would tell.

## Related, found along the way

- The prod EC2 role (`minecraft-prod-ec2-role`) has no policies attached, while the test role has `AmazonSSMManagedInstanceCore`. Commit 3822731 seems to have been applied to test only, so SSM Run Command doesn't work on prod.

## Measuring it again

On the instance:

```bash
# warnings per 10 min, with total lag
for b in -2 -1; do journalctl -b $b --no-pager -o short-iso | grep "Can't keep up" \
  | sed -E 's/^(.{15}).*Running ([0-9]+)ms.*/\1 \2/' \
  | awk '{c[$1]++; s[$1]+=$2} END{for(k in c) print k"0", c[k], s[k]"ms"}' | sort; done

# map build runs
journalctl -b -1 --no-pager -o short-iso -u 'minecraft-map-build@*' | grep -E "Starting|Consumed|rendering the whole"
```

CloudWatch: `AWS/EC2` `CPUUtilization`, `CPUCreditBalance` and `CPUSurplusCreditBalance` for the instance, at a 300s period.
