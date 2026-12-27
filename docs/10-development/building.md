# Building Universal Recovery Engine

URE produces self-contained static binaries (`CGO_ENABLED=0`) targeting Linux, Windows, and macOS on both `amd64` and `arm64`.

## Standard Local Builds

```bash
# Linux / macOS
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/ure ./cmd/ure
```

```powershell
# Windows (PowerShell)
$env:CGO_ENABLED = "0"
go build -trimpath -ldflags="-s -w" -o bin\ure.exe .\cmd\ure
```

Build flags explained:
- `CGO_ENABLED=0`: Enforces zero C-library linkage (pure-Go SQLite via `modernc.org/sqlite`, pure-Go Zstd, pure-Go PostgreSQL wire driver `pgx/v5`).
- `-trimpath`: Strips local build filesystem paths for reproducible binaries and privacy hygiene.
- `-ldflags="-s -w"`: Strips symbol table and DWARF debug info for smaller release artifacts (omit `-s -w` when debugging with Delve; see [Debugging](debugging.md)).

## Cross-Compilation Matrix

| Target OS | Target Arch | Command |
| --- | --- | --- |
| Linux | `amd64` | `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o dist/ure-linux-amd64 ./cmd/ure` |
| Linux | `arm64` | `CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o dist/ure-linux-arm64 ./cmd/ure` |
| Windows | `amd64` | `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -o dist/ure-windows-amd64.exe ./cmd/ure` |
| Windows | `arm64` | `CGO_ENABLED=0 GOOS=windows GOARCH=arm64 go build -trimpath -o dist/ure-windows-arm64.exe ./cmd/ure` |
| macOS | `arm64` | `CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -o dist/ure-darwin-arm64 ./cmd/ure` |
| macOS | `amd64` | `CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 go build -trimpath -o dist/ure-darwin-amd64 ./cmd/ure` |

`make build` builds for the current platform and also stamps the version, commit and build date.

## Releases

Pushing a tag such as `v0.1.0` starts `.github/workflows/release.yml`. It tests the tagged commit, builds all six targets, packs them as `ure_<version>_<os>_<arch>.tar.gz` (`.zip` for Windows), writes `SHA256SUMS.txt` over these archives, signs that file with Sigstore, and publishes everything as a GitHub Release. To publish an existing tag again, start the workflow by hand and enter the tag.

## SDK Builds

- **Python**: Pure source distribution (`sdks/python/`); no native compilation step.
- **TypeScript / Node.js**: `cd sdks/typescript && npm ci && npm run build`.
- **PHP**: Pure PSR-4 package (`sdks/php/`); validate with `composer validate --strict`, test with `composer install && composer test`.

## Container Build

```bash
docker build -t ure:0.1.0 .
```

See [Docker Installation](../02-getting-started/docker-installation.md) for multi-stage Dockerfile details.
