# Infrastructure (Terraform)

Terraform configuration for the Minecraft server infrastructure on AWS.

## Environments

| Environment | Directory | Purpose |
|-------------|-----------|---------|
| `prod/` | Production | Live server |
| `test/` | Testing | Test server |
| `global/` | Shared | Account-wide resources (GitHub Actions IAM role) |
| `minimal/` | Starter | Minimal config for new deployments |

## Domain Structure

### Production
| Domain | Service | Notes |
|--------|---------|-------|
| `{zone}` | EC2 (game server) | A/AAAA records |
| `www.{zone}` | CloudFront (www) | Manager app |
| `maps.{zone}` | CloudFront (maps) | Worlds app + map viewer |

### Test
| Domain | Service | Notes |
|--------|---------|-------|
| `test.{zone}` | EC2 (game server) | A record |
| `www.test.{zone}` | CloudFront (www) | Manager app |
| `maps.test.{zone}` | CloudFront (maps) | Worlds app + map viewer |

### CloudFront Routes

**www.* distribution (manager app):**
- `/` → Manager app (webapp bucket)
- `/api/*` → API Gateway (Lambda functions)

**maps.* distribution (worlds app):**
- `/` → Worlds app (webapp-maps bucket)
- `/api/*` → API Gateway (Lambda functions)
- `/maps/*` → Maps S3 bucket (uNmINeD exports)

## Modules

| Module | Purpose |
|--------|---------|
| `networking/` | VPC, subnets, internet gateway, route tables |
| `s3_buckets/` | Four buckets: webapp, webapp-maps, maps, backups |
| `ec2_role/` | IAM role for EC2 (S3, Route53 and SSM access) |
| `map_builder/` | [Manual and event-driven Fargate Spot map builds](../map-builder/README.md#automatic-trial) in test only |
| `mc_stack/` | EC2 instance, security groups, EBS volumes |
| `api_lambda/` | Lambda functions + API Gateway + Route53 DNS |
| `web_ui/` | CloudFront distribution + S3 bucket policies |
| `acm_certificate/` | ACM wildcard certificate with DNS validation |
| `dns_records/` | Route53 A/AAAA records |
| `github_actions_role/` | IAM role + OIDC for GitHub Actions CI/CD |

## Map builds on the game host

Set these inputs inside the existing `mc_stack` module block to render locally
and serve the files from the host.

```hcl
map_build_mode       = "shutdown"
serve_local_maps     = true
upload_shutdown_maps = false
```

| Mode | Automatic work on the game host |
| --- | --- |
| `shutdown` | Render after idle shutdown stops Minecraft and finishes the backup. |
| `offbox` | Leave rendering to a separately provisioned builder. |
| `disabled` | Skip map work entirely. |

Every explicit mode disables the old map timers and preserves world backups.
Both flags default to false and require `shutdown` when enabled. Local serving
starts Caddy and opens ports 80 and 443. Upload requires `map_bucket` and
syncs without deleting existing objects. The uploader reads the published
`maps/world_manifest.json` to preserve other worlds in both shared listings.
A direct EC2 stop bypasses local rendering.

**Migration** — Release the updated CLI and bake the shared AMI before
selecting a mode. Changes to user data replace the instance in every mode,
including a return to legacy.
Omitting the mode preserves legacy timers, Caddy and ingress for unmigrated
stacks. The optional [Fargate example](../map-builder/README.md#automatic-trial) writes to an
isolated prefix. Selecting `offbox` alone would stop live map updates.
See the [rollout plan](../docs/plans/offbox-map-builder.md).

## Module Dependencies

```
networking
    ↓
s3_buckets ──────────────────┐
    ↓                        ↓
ec2_role ───→ mc_stack ───→ api_lambda
                               ↓
                            web_ui ←── acm_certificate
                               ↓
                          dns_records
```

## Key Differences: Test vs Prod

| Aspect | Test | Prod |
|--------|------|------|
| Instance type | t3.small | t3.medium |
| VPC CIDR | 10.0.0.0/16 | 10.1.0.0/16 |
| Custom domains | `www.test.{zone}`, `maps.test.{zone}` | `www.{zone}`, `maps.{zone}` |
| ACM certificate | `*.test.{zone}` | `*.{zone}` |
| Geo restrictions | US, CA, MX only | None |
| Route53 zone | References existing | Creates/manages zone |

## Usage

```bash
# Initialize
cd infra/test  # or prod
terraform init

# Plan changes
terraform plan

# Apply changes
terraform apply

# View outputs
terraform output
```

## S3 Buckets

Each environment creates four buckets:

| Bucket | Purpose | Features |
|--------|---------|----------|
| `{name}-webapp` | Manager app (www.*) | Website config, CloudFront access |
| `{name}-webapp-maps` | Worlds app (maps.*) | Website config, CloudFront access |
| `{name}-maps` | uNmINeD map exports | Versioning, encryption, CloudFront access |
| `{name}-backups` | World backups | Versioning, encryption. No lifecycle rules: `minecraftctl backup prune` handles retention |

## CloudFront

Two distributions per environment:

**www.* distribution:**
- **webapp-origin** → S3 webapp bucket (OAC access)
- **api-origin** → API Gateway (HTTPS only)

**maps.* distribution:**
- **webapp-origin** → S3 webapp-maps bucket (OAC access)
- **api-origin** → API Gateway (HTTPS only)
- **maps-origin** → S3 maps bucket (OAC access)

CloudFront function `maps-append-index.js` handles directory-style requests under `/maps/*`.
