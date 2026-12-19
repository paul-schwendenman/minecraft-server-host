# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Project Overview

On-demand Minecraft server infrastructure on AWS. Web app controls EC2 instances that auto-shutdown when idle.

## Tool Versions

This project uses **asdf** for version management. Ensure shims are in PATH:

```bash
export PATH="/Users/paul/.asdf/shims:$PATH"
```

Tools managed: go, node, python, terraform, packer

## Build Commands

```bash
make control|details|worlds  # Build individual lambda -> dist/<name>.zip
make lambdas                 # Build all lambdas
make ui                      # Build minecraft-ui/apps/manager
make deploy                  # Deploy lambdas + UI to AWS (manual)
```

**UI dev**: `cd minecraft-ui && pnpm install && pnpm dev:manager`

**minecraftctl CLI**: See `minecraftctl/README.md` for Go build commands.

**Packer AMIs**: See `packer/readme.rst` for AMI build commands.

## Testing & Validation

| Subproject | Command |
|------------|---------|
| minecraftctl | `cd minecraftctl && go test ./...` |
| map-builder | `python3 -B -m unittest discover -s map-builder` from the repo root. See [map-builder/README.md](map-builder/README.md) for the Docker smoke test. |
| lambda/* | `cd lambda/<name> && uv run pytest tests/ -v` |
| minecraft-ui | `cd minecraft-ui && pnpm -r test` |
| packer | `cd packer && bats tests/*.bats` |

For server-side changes (packer scripts, systemd units, autoshutdown), also try the branch on the test instance: see `docs/test-instance.md` and the `test-instance` skill.

## Pre-commit Checks

**Always run formatting/linting before committing:**

| Subproject | Command |
|------------|---------|
| minecraftctl | `go fmt ./...` |
| minecraft-ui | `pnpm -r format && pnpm -r lint` |
| infra | `terraform fmt -recursive` |
| packer | `packer fmt .` |

## CI/CD Deployments

Lambdas and UI apps auto-deploy to test on push to `master`; prod is a manual run of the same workflows. See `docs/github-actions.md` for details.

| Component | Workflow | Trigger |
|-----------|----------|---------|
| Lambdas | `lambdas-deploy.yml` | Auto on `lambda/` changes |
| Worlds App | `worlds-deploy.yml` | Auto on `apps/worlds/` or `libs/` changes |
| Manager App (legacy) | `manager-deploy.yml` | Auto on `apps/manager/` or `libs/` changes |

## Architecture

- `lambda/` - Python Lambda functions:
  - `control/` - EC2 start/stop/status (FastAPI/Mangum)
  - `details/` - Minecraft server ping
  - `worlds/` - Map manifest API (reads from S3, enriches with preview URLs)
- `minecraft-ui/` - pnpm monorepo with Svelte 5 apps (`@minecraft/*` packages)
- `minecraftctl/` - Go CLI for server-side world/map management (see `minecraftctl/CLAUDE.md`)
- `map-builder/` - Off-box renderer that restores Restic snapshots and runs minecraftctl and uNmINeD in a container. Automatic test builds run on Fargate Spot.
- `packer/` - AMI builds: base.pkr.hcl (foundation) → minecraft.pkr.hcl (server)
- `infra/` - Terraform infrastructure (see `infra/README.md`)
  - `test/` and `prod/` environments with separate VPCs
  - `modules/` - Shared: networking, s3_buckets, ec2_role, mc_stack, map_builder, api_lambda, web_ui, acm_certificate, dns_records

## Agent Usage

Use subagents to keep context focused:

**Explore agent** - Use for:
- "How does X work?" questions
- Finding where functionality is implemented
- Understanding cross-component interactions (Lambda ↔ UI ↔ minecraftctl)

**Plan agent** - Use for:
- Changes spanning multiple subprojects
- New Lambda endpoints that need UI changes
- Infrastructure changes (Terraform + Packer)

**Bash agent** - Use for:
- Running test suites across subprojects
- Build operations
- Git operations
