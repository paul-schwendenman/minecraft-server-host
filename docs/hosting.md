# Hosting on AWS

## What does a month cost?

Suppose your group runs the server for 40 hours a month, including startup and idle time. Using the [test environment](../infra/test/main.tf) sizes and illustrative US dollar rates, the three main host charges come to **$4.23**.

| Resource | Calculation | Monthly cost |
| --- | --- | ---: |
| [Linux On-Demand t3.small](https://aws.amazon.com/ec2/instance-types/t3/) | 40 hours × $0.0208 | $0.83 |
| [Public IPv4](https://aws.amazon.com/vpc/pricing/) | 40 hours × $0.005 | $0.20 |
| [gp3 storage](https://aws.amazon.com/ebs/pricing/) | (8 GB root + 32 GB world data) × $0.08 | $3.20 |

The same three items total **$22.03** at 730 hours. Stopping EC2 saves about **$17.80** in this example. Both volumes stay provisioned for the full month.

This subtotal excludes domain registration, Route 53, image builds and snapshots, S3 maps and backups, traffic, CloudFront, API Gateway, Lambda, logs, surplus CPU credits and taxes. Check your region and expected usage in the [AWS Pricing Calculator](https://calculator.aws/) before deploying.

The [test map builder](../infra/test/map_builder.tf) also adds costs outside
this subtotal. Budget for Fargate Spot tasks after EC2 stops, Step Functions
executions, private ECR image storage and separate S3 test output.

## Prepare your account

The [test stack](../infra/test/main.tf) is an example to customize for your account. It creates billable resources. For a local demo, [run Worlds with sample data](../README.md#run-the-web-app-locally).

With Git installed, clone the repository before editing the example.

```sh
git clone https://github.com/paul-schwendenman/minecraft-server-host.git
cd minecraft-server-host
```

1. Install AWS CLI, Packer, Terraform, Python 3.13, uv, zip, Node.js and pnpm. See [project tool versions](../.tool-versions) for Packer and Terraform. The [Lambda build](../Makefile) targets Python 3.13 even though the root Python pin is 3.12.
2. Configure an AWS profile named `minecraft`. The examples use Ohio (`us-east-2`) for the server and Virginia (`us-east-1`) for CloudFront certificates.
3. In `infra/test/main.tf`, replace the Route 53 zone with a public zone you control. Set the S3 module's name to a globally unique prefix. Replace the SSH source address with your own administrator CIDR and select an existing EC2 key pair in Ohio.
4. Store a strong restic password in your secret manager. Terraform prompts for it during planning. Keep a recovery copy separate from the host. Protect Terraform state and saved plans because they can contain secrets.

### Prepare the optional map trial

The checked-in [test configuration](../infra/test/map_builder.tf) enables
automatic builds for `default`. It writes to `map-builder-test/automatic/`.
With the default timer configuration, the game host publishes the live maps.

For a fresh account, set `enabled = false` in the module's `automatic` block
before the first apply. Remove `legacy_config_snapshot` unless you have a
retained `all` snapshot in your own repository to supply missing map settings.
Disabling the trigger still provisions the builder resources. To omit the
trial entirely, remove `infra/test/map_builder.tf` from your copy before deploying.

## Decide who can play and who can run the server

- **Server controls.** The [API routes](../infra/modules/api_lambda/main.tf) have no authorizer. Anyone who can reach the control API can request a start or stop. For private controls, implement [API Gateway authorization](https://docs.aws.amazon.com/apigateway/latest/developerguide/http-api-access-control.html) and the corresponding browser authentication before deploying. Protect the direct API endpoint as well as the website. CORS alone does not authenticate requests.
- **Game access.** The [security group](../infra/modules/mc_stack/main.tf) allows public Minecraft connections on TCP 25565, plus HTTP and HTTPS. Review those rules before applying. For a private game, enable Minecraft's allowlist for each world and add your players. The allowlist governs joining the game only.
- **Maps.** Review who can view the published maps before exporting private builds or coordinates.

## Build the host and apps

Run these commands from the repository root.

```sh
export AWS_PROFILE=minecraft
export AWS_REGION=us-east-2
aws sts get-caller-identity
make lambdas
(
  cd minecraft-ui
  pnpm install --frozen-lockfile
  pnpm build:data
  pnpm build:ui
  pnpm build:worlds
)
```

Check the account ID before continuing. Terraform reads the three Lambda archives from `dist/` during planning.

The base image needs a private S3 copy of the pinned Linux x64 uNmINeD CLI archive. Set `ARTIFACTS_BUCKET` to an existing bucket you control. If the archive is missing, use the [artifact helper](../scripts/unmined-artifact.sh) with `upload <tarball>` and compare its version and SHA-256 with [the pin](../packer/unmined.auto.pkrvars.hcl) before building.

```sh
(
  set -eu
  : "${ARTIFACTS_BUCKET:?Export your artifact bucket name first}"
  export ARTIFACTS_BUCKET
  cd packer
  packer init minecraft.pkr.hcl
  version=$(awk -F'"' '/version *=/ {print $2}' unmined.auto.pkrvars.hcl)
  sha=$(awk -F'"' '/sha256 *=/ {print $2}' unmined.auto.pkrvars.hcl)
  url=$(../scripts/unmined-artifact.sh presign "$version" "$sha")
  packer build -var-file=minecraft_jars.auto.pkrvars.hcl \
    -var-file=unmined.auto.pkrvars.hcl -var "unmined_cli_url=$url" base.pkr.hcl
  packer build -var-file=minecraft_jars.auto.pkrvars.hcl minecraft.pkr.hcl
)
```

See the [Packer guide](../packer/readme.rst) for build details. Confirm the new image is the most recent account-owned AMI matching `minecraft-ubuntu-*` in Ohio.

## Deploy and verify

```sh
terraform -chdir=infra/test init
terraform -chdir=infra/test validate
terraform -chdir=infra/test plan
```

Review the selected AMI, DNS records, public access, storage and estimated costs. Once satisfied, run the following and review the final plan before confirming.

```sh
terraform -chdir=infra/test apply
```

If you kept the trial, the first apply creates an empty private ECR repository.
Install Docker and jq, then build and push the exact image tag from Terraform.
Run from the repository root with `ARTIFACTS_BUCKET` exported.

```sh
(
  set -eu
  image=$(terraform -chdir=infra/test output -json map_builder | jq -er .image)
  registry=${image%%/*}
  aws ecr get-login-password | docker login --username AWS --password-stdin "$registry"
  trap 'docker logout "$registry"' EXIT
  map-builder/build.sh "$image"
  docker push "$image"
)
```

Confirm the configured worlds have per-world snapshots containing `world/`
and `map-config.yml`. Follow the [automatic trial](../map-builder/README.md#automatic-trial)
to test a manual execution. Then set `enabled = true` and review and apply
the Terraform change to start builds on subsequent EC2 stops.

Publish Worlds to the web app bucket for the maps site. The separate map export bucket holds game data. The legacy Manager site has its own [deployment workflow](../.github/workflows/manager-deploy.yml).

```sh
bucket=$(terraform -chdir=infra/test output -raw webapp_maps_bucket_name) &&
  aws s3 sync minecraft-ui/apps/worlds/build/ "s3://$bucket/"
terraform -chdir=infra/test output -raw webapp_maps_url
```

Open the printed URL. Confirm that access matches your policy, start a world if stopped, and join using the game hostname shown in Controls. Check that your name appears, disconnect, and verify the instance stops after two empty checks. Start it again and confirm your changes persisted.

For subsequent updates, configure [GitHub Actions](github-actions.md) and [AWS OIDC](github-actions-aws-oidc.md). Terraform ignores changes to deployed Lambda code after creation.

**Before teardown**, verify a restorable backup outside the stack. The world volume has destruction protection, while the [S3 module](../infra/modules/s3_buckets/main.tf) allows Terraform to delete populated buckets, including backups. Review a destroy plan and account for retained volumes and AMI snapshots.
