# Minecraft Server Management UI

Legacy control panel for starting/stopping the Minecraft server.

## Development

```bash
pnpm install
pnpm dev
```

## Deployment

**CI/CD (recommended):** Push changes to `master`. The `manager-deploy.yml` workflow deploys to test when this app or `libs/` changes. To deploy to prod, run it by hand from GitHub Actions.

**Manual:**

```bash
pnpm build
aws s3 sync dist/ s3://minecraft-test-webapp --delete
aws cloudfront create-invalidation --distribution-id E3BPLU2Q4JQ4EI --paths "/*"
```

Or use `make deploy-ui` from repo root.
