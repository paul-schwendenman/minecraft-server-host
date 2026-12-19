# Map builder

This is the manual test stage of the [off-box plan](../docs/plans/offbox-map-builder.md).
One invocation renders a single pinned world snapshot from scratch. It runs as
UID 25565 and needs a writable home directory and sufficient temporary space
for restic, the restored world and output. No game server or systemd is needed.

## Build and check

From the repository root with Docker BuildKit and AWS read access to the
artifact mirror, run the following on a Linux AMD64 Docker host.

```sh
AWS_PROFILE=minecraft AWS_DEFAULT_REGION=us-east-2 map-builder/build.sh
python3 -B -m unittest discover -s map-builder
docker run --rm --network none --platform linux/amd64 \
  --tmpfs /srv:uid=25565,gid=25565 \
  -v "$PWD/minecraftctl/testdata/default/world/level.dat:/fixture.dat:ro" \
  -v "$PWD/map-builder/smoke.py:/smoke.py:ro" \
  --entrypoint python3 minecraft-map-builder:local /smoke.py
```

The optional first build argument overrides the image tag. The build uses
the current checkout's CLI, the AMI's pinned uNmINeD archive and restic
0.18.1. AWS credentials stay on the host. The smoke test creates its own
local restic repository, a synthetic Anvil chunk and a map configuration.
Run it only in the disposable container above. Docker Desktop's QEMU on
ARM can fail at Go startup with `taggedPointerPack`.

## Run

Provide `RESTIC_REPOSITORY` and `RESTIC_PASSWORD` (or `RESTIC_PASSWORD_FILE`).
For S3, give the task role access to read the repository and manage its
restic locks. Keep secrets out of the image and arguments.

```sh
docker run --rm --platform linux/amd64 \
  -e RESTIC_REPOSITORY -e RESTIC_PASSWORD \
  -v "$PWD/results:/results" minecraft-map-builder:local \
  default "$SNAPSHOT_ID" --export /results/first
```

This example assumes repository connectivity and any required credentials
are already available inside the container. The results mount must be
writable by the builder. The export directory must be new. It contains
`maps/` and `plan.json`. Compare a subsequent render against that plan
with `--previous /results/first/plan.json`. Omit both `--export` and
`--publish` to log counts and discard the render.

Use a snapshot tagged with the world, containing both
`/srv/minecraft-server/<world>/world` and its sibling `map-config.yml`.
The snapshot prefix must be unique. Older backups missing configuration
fail closed. For a full server backup use `--all-snapshot` with an ID
tagged `all`. Both modes restore only the requested world data and its
config. Use `--webp` to override legacy JPEG settings in scratch. The
resulting inventory records the override. This first version handles periodic and daily maps with simple
names matching their output directories. It rejects configurations with
manual maps or custom output paths to avoid overwriting their listings.

## Isolated S3 test

Pass `--publish BUCKET --run NAME` instead of exporting. The only destination
is `map-builder-test/NAME/` in that bucket. Grant read/write access to that
prefix and sufficient ListBucket access for missing objects to return 404.
Use a private test destination. Keep **one writer per namespace**.

- `maps/` holds the same world and aggregate layout as the UI. Other worlds
  are reconstructed from the prior aggregate manifest when generating indexes.
- `state/<world>.json` holds a SHA-256 inventory and source snapshot ID.
  Each run renders from scratch, uploads changed payloads, then manifests,
  then aggregate indexes. It never deletes objects.
- Publication is in place. An interrupted publish can leave mixed files.
  The state is invalidated before the first payload write so a retry uploads
  all files. There is no distributed lock, automatic retry or cleanup yet.

Production publication, scheduling, snapshot selection and duplicate-run
suppression belong to the deployment phase. This image has no live-prefix
switch.

## Manual Fargate test

The [test stack](../infra/test/map_builder.tf) provisions a private immutable
ECR repository, an ECS task definition, a Spot-capable cluster, a public
subnet attachment with outbound HTTPS only, and 14-day CloudWatch logs.
The execution role injects the existing test restic password from an SSM
SecureString. The task can read test backups and change repository locks.
It can list the maps bucket but can only read and write objects under
`map-builder-test/`. No service, scheduled tasks or game server changes.

Use the checkout holding the existing test Terraform state and variables.
Never initialize a second state for that environment. After reviewing and
applying the test stack and pushing the matching image, run from the repo root.

```sh
export AWS_PROFILE=minecraft AWS_DEFAULT_REGION=us-east-2
terraform -chdir=infra/test output -json map_builder |
  map-builder/run-test.sh default ef455941 webp-replay --all-snapshot --webp
```

If a targeted apply omitted the root output, obtain the same module value
with `echo 'jsonencode(module.map_builder.manual)' | terraform -chdir=infra/test console | jq -r .`.
Use the same Terraform output to check every expected object key, match
the aggregate entry against the world manifest, and compare the hashes
of each map manifest, preview and a sampled tile.

```sh
terraform -chdir=infra/test output -json map_builder |
  python3 -B map-builder/verify-test.py default webp-replay
```

Choose a retained snapshot ID. Reusing a run name compares with the last
successful publication in that namespace. The helper waits for STOPPED and
prints the exit code and recent logs. Interrupting it does not cancel ECS.

For an image update, choose a new immutable tag. Build and push the image
before updating `image_tag` and applying the task revision. Use a private
registry because the image contains the mirrored renderer.

```sh
image=$(terraform -chdir=infra/test output -json map_builder | jq -r .image)
image="${image%:*}:$NEW_TAG"
aws ecr get-login-password | docker login --username AWS --password-stdin "${image%%/*}"
map-builder/build.sh "$image"
docker push "$image"
docker logout "${image%%/*}"
```
