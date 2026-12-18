# Off-box map builder

Status: **idea, not started** (2026-12-17). Move map rendering off the game server's AMI. A separate builder renders maps from the world backups while the server is off, on a schedule.

## Why

- Map builds compete with the game for CPU. The 2026-12-16 "Can't keep up" lag was `minecraft-map-build@default` running back to back on a t3.medium ([map-build-lag.md](map-build-lag.md)).
- Map work adds weight to the AMI and the boot path: uNmINeD, the build/upload units and timers, the build lock, and the map-job checks in `autoshutdown.sh`.
- A builder that doesn't need the server running can also render worlds that aren't loaded, and old snapshots.

## What already exists

- **A copy of the world off the server.** The stop-time restic backup writes a snapshot to S3 every session. The builder reads from that, not from the EBS volume: `aws_ebs_volume.world` attaches to one instance at a time, so a second reader would collide with a server start.
- **A tool that runs anywhere.** `minecraftctl map build` / `map manifest` only need a worlds dir, a maps dir, and `/opt/unmined/unmined-cli`.
- **An image to start from.** `packer/docker.pkr.hcl` already builds Ubuntu + uNmINeD + minecraftctl.
- **Maps the UI reads only from S3.** The UI reads maps from the maps bucket via the worlds lambda and CloudFront, never from the server's disk. If the builder writes the same layout, nothing changes for the UI.

## Design sketch

1. **Trigger**: a nightly EventBridge schedule. A possible later addition: run as soon as the stop-time backup lands, using a marker object the server writes to S3 when the backup finishes.
2. **Change check**: for each world, compare the newest restic snapshot ID with one stored in the map's `manifest.json` (a new field). If they match, skip the world. A new snapshot only exists after a session, so this is exact and costs no restore. The region-mtime check from the lag fix still works after a restore (restic keeps mtimes) and decides which maps in the world need rendering.
3. **Compute**: an ECS task on Fargate Spot, or AWS Batch. Lambda is out because of its 15-minute limit (old's overworld took about 58 minutes to render). Size it around 4 vCPU and 8 GB, with enough ephemeral storage for the world plus tiles (Fargate allows up to 200 GB).
4. **Job**: `restic restore latest --tag <world>` into scratch, pull the existing `manifest.json` files from S3, `minecraftctl map build now <world> --schedule <all>`, `map manifest --update-index`, then sync to the maps bucket.
5. **Infra**: a new Terraform module (`map_builder`) with the ECS cluster/task definition, an ECR repo, an IAM role (read the backup bucket, read/write the maps bucket), the restic password from SSM/Secrets Manager, the schedule rule, and CloudWatch logs. Plus a CI workflow to build and push the image.

## What leaves the AMI

uNmINeD, `minecraft-map-build@`/`-daily@` services and timers, `minecraft-map-backup@`, the map build lock, the map-job checks in `autoshutdown.sh`, and the uNmINeD check in `mc-healthcheck.sh`. `minecraftctl` stays, and keeps its map commands for the builder and for local use.

## Open questions

- **Live maps during play.** Today periodic maps rebuild every 15 minutes while someone plays. Off-box, they only update after the server stops. Decide whether that's fine, or whether to keep one cheap low-zoom map on the server and move the rest.
- **Restore time.** This depends on world size; measure `restic restore` of `default` from inside AWS. If it's slow, keep a cached restore (EFS or a small persistent volume) and update it incrementally.
- **Upload churn.** A fresh render gives every tile a new mtime, so `aws s3 sync` re-uploads everything. Options: `--size-only`, compare content hashes, or render into a dir seeded from S3.
- **restic locks.** A restore takes a shared lock, but `prune` takes an exclusive one. The builder should retry, or run outside the prune window.
- **Range renders.** Ranges-only builds save and restore `unmined.map.properties.js` (`pkg/maps/build.go`). The builder must fetch that file from S3 along with the manifests, or ranges-only builds will break.
- **Where config lives.** `map-config.yml` sits in the world dir, so it comes with the restore. Check it's included in the restic snapshot, not excluded.

## Relationship to current work

- Ship the [map-build-lag](map-build-lag.md) rollout anyway. It's done and fixes the immediate lag. The builder replaces it later.
- The map parts of [job-aware autoshutdown](shutdown-after-jobs-plan.md) (#204) become unnecessary once maps leave the box. The backup parts stay.

## Rough phases

1. Measure: restore time and world sizes, and run one build in the docker image locally against a restored snapshot.
2. Builder image + Terraform module on test, triggered by hand. Compare its output with the on-box maps.
3. Nightly schedule on test, then prod. Disable the on-box map timers but leave them in the AMI.
4. Remove map building from the AMI.
