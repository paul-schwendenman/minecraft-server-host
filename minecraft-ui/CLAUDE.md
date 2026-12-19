# Minecraft UI Monorepo

pnpm monorepo with Svelte 5 apps and shared libraries.

## Structure

```
apps/
  manager/    # Legacy control panel (Vite + Svelte 5)
  worlds/     # Map viewer (SvelteKit + static adapter)
libs/
  ui/         # Shared UI components
  data/       # Shared data types/utilities
```

## Development

```bash
pnpm install
pnpm dev:manager    # Run manager app
pnpm dev:worlds     # Run worlds app (from apps/worlds: pnpm dev)
```

## Build

```bash
# From monorepo root
pnpm -r build       # Build all

# Individual apps
cd apps/manager && pnpm build   # Output: dist/
cd apps/worlds && pnpm build    # Output: build/
```

## Test & Lint

```bash
pnpm -r test                     # Run all tests
pnpm -r lint                     # Run linting
pnpm -r check                    # Type checking (svelte-check)
pnpm -r format                   # Format code (prettier)
```

## Deploy

**CI/CD (recommended):**
- Worlds app: Push to `master` triggers `worlds-deploy.yml` (auto)
- Manager app (legacy): push to `master` triggers `manager-deploy.yml` (auto)
- Pushes deploy to test. For prod, run the workflow by hand and pick `prod`

**Manual:** `make deploy-ui` (manager) or `make deploy-ui-worlds` (requires AWS credentials; build the app first)

## Test Environment

| App | S3 bucket | CloudFront |
|-----|-----------|------------|
| Manager | `minecraft-test-webapp` | `E3BPLU2Q4JQ4EI` |
| Worlds | `minecraft-test-webapp-maps` | `E2GIA1M21CFBMB` |
