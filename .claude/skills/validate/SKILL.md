---
name: validate
description: Run the full validation suite (tests, linters and formatters) across minecraftctl, the lambdas, minecraft-ui and packer, then report passes and failures. Use before creating a PR or when asked to run all checks.
---

# Validate

Run full validation suite before creating a PR. Checks all subprojects.

## Usage

`/validate`

## Checks Performed

### minecraftctl (Go)
```bash
cd minecraftctl
go test ./...
go vet ./...
go fmt ./... # Check for unformatted files
```

### Lambda Functions (Python)
```bash
cd lambda/control && uv run pytest tests/ -v
cd lambda/details && uv run pytest tests/ -v
cd lambda/worlds && uv run pytest tests/ -v
```

### UI (Svelte/TypeScript)
```bash
cd minecraft-ui
pnpm -r test
pnpm -r lint
pnpm -r check
```

### Packer (Bats)
```bash
cd packer && bats tests/*.bats
```

## Behavior

1. Run all checks across all subprojects
2. Collect failures and report at the end
3. Exit with summary: X passed, Y failed
4. If all pass, confirm ready for PR
