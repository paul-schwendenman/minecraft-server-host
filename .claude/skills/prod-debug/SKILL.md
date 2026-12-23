---
name: prod-debug
description: Debug the production Minecraft server - control and worlds API endpoints, SSH and minecraftctl commands, hot-updating scripts or the CLI without a new AMI, the maps S3 layout, and blank or stale map previews. Use when investigating a problem on prod or deploying a fix to the running instance.
---

# Production Debugging

Use the production game hostname from your deployment's `route53_dns_name`
as `PROD_HOST` and set `SSH_KEY` to your private key path. Confirm the target
before connecting. The examples assume the web domains `www.$PROD_HOST`
and `maps.$PROD_HOST`. Check the `webapp_www_url` and `webapp_maps_url`
outputs in `infra/prod` if your domains differ.

## Deploying minecraftctl to Prod

```bash
# Build for Linux
cd minecraftctl && make build-linux-amd64

# Copy to server (must be running - see below)
scp -i "${SSH_KEY:?}" minecraftctl-linux-amd64 ubuntu@"${PROD_HOST:?}":/tmp/

# Install on server
ssh -i "${SSH_KEY:?}" ubuntu@"${PROD_HOST:?}" "sudo install -m 755 /tmp/minecraftctl-linux-amd64 /usr/local/bin/minecraftctl"
```

## Hot Updating Scripts with Packer

Use `packer/ssh.pkr.hcl` to deploy updated scripts to the running server without building a new AMI:

```bash
cd packer

# Copy all scripts to /tmp/scripts/ on the server
packer build \
  -var "test_host=${PROD_HOST:?}" \
  -var "test_private_key=${SSH_KEY:?}" \
  ssh.pkr.hcl
```

To run specific install scripts, uncomment the relevant provisioners in `ssh.pkr.hcl`:

```hcl
provisioner "shell" { script = "scripts/minecraft/install_map_backup.sh" }
```

This is useful for:
- Testing script changes on prod before baking a new AMI
- Hot-fixing issues without a full AMI rebuild
- Iterating on provisioning scripts during development

## Prerequisites

The EC2 server may be stopped. Before SSH:

1. **Check status:** `curl -s "https://www.${PROD_HOST:?}/api/status"`
2. **Start if needed (ask the user first):** `curl -s -X POST "https://www.${PROD_HOST:?}/api/start"`
3. **Sync DNS:** `curl -s -X POST "https://www.${PROD_HOST:?}/api/syncdns"`
4. **Wait for running state** before SSH

The firewall allows SSH from specific IPs only. If blocked, user must update Terraform.

## Control API

Base URL: `https://www.$PROD_HOST/api/`

| Endpoint | Method | Description |
|----------|--------|-------------|
| `/status` | GET | Server state, IP, DNS record |
| `/start` | POST | Start EC2 instance |
| `/start?world=<name>` | POST | Start a stopped instance into that world |
| `/switch?world=<name>` | POST | Switch worlds on a running, empty server |
| `/stop` | POST | Stop EC2 instance |
| `/syncdns` | POST | Sync Route53 DNS with current IP |

## Worlds API

Base URL: `https://maps.$PROD_HOST/api/`

| Endpoint | Method | Description |
|----------|--------|-------------|
| `/worlds` | GET | List all worlds with previewUrl, mapUrl |
| `/worlds/{name}` | GET | World details with maps array |
| `/worlds/{name}/{map}` | GET | Individual map details |

## SSH Commands

```bash
# SSH into prod (after server started)
ssh -i "${SSH_KEY:?}" ubuntu@"${PROD_HOST:?}"

# World info (needs sudo for level.dat access)
sudo minecraftctl world info <world>

# Regenerate map preview
sudo minecraftctl map preview <world> <map> --log-level verbose

# Rebuild manifests (regenerates all previews)
sudo minecraftctl map manifest <world>

# Sync maps to S3
sudo minecraftctl map backup start <world>

# Check systemd service logs
sudo journalctl -u minecraft-map-backup@<world> -n 50 --no-pager
```

## S3/CloudFront Structure

Maps bucket: `terraform -chdir=infra/prod output -raw map_bucket_name`
CloudFront: `maps.$PROD_HOST`

```
maps/
├── world_manifest.json      # All worlds list
├── {world}/
│   ├── manifest.json        # World metadata
│   ├── preview.png          # World preview (copied from overworld)
│   └── {map}/
│       ├── manifest.json    # Map metadata
│       ├── preview.png      # Map preview
│       └── [tiles/]         # uNmINeD web tiles
```

Preview URLs are relative paths like `/maps/default/preview.png` served via CloudFront.

## Common Issues

### Blank preview images
- Check spawn coordinates: `sudo minecraftctl world info <world>`
- Spawn at (0,0,0) usually means format issue or unexplored area
- Minecraft 1.21+ uses `Data.spawn.pos` array instead of `Data.SpawnX/Y/Z`
- Verify chunks exist at spawn location in region files

### Preview not updating
1. Regenerate: `sudo minecraftctl map preview <world> overworld`
2. Rebuild manifest: `sudo minecraftctl map manifest <world>`
3. Sync to S3: `sudo minecraftctl map backup start <world>`
4. CloudFront may cache - check S3 directly or wait for TTL
