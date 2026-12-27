# Development Setup

Set up a local engineering environment for developing the Universal Recovery Engine core (`cmd/ure`, `internal/`, `pkg/uresdk/`), polyglot SDKs (`sdks/`), and documentation (`docs/`).

## Required & Optional Toolchains

| Component | Version | Purpose |
| --- | --- | --- |
| Go | `1.26+` | Core Zero-CGO binary and Go SDK |
| Python | `3.10+` | Python SDK (`sdks/python/`) and E2E verification |
| Node.js | `20+` | TypeScript / Node.js SDK (`sdks/typescript/`) |
| PHP | `8.1+` + Composer | PHP SDK (`sdks/php/`) |
| Git | `2.40+` | Version control |

Because URE compiles strictly with `CGO_ENABLED=0`, **no GCC, Clang, MinGW, or MSVC toolchain is required** to build or run unit tests.

## Cloning & Verifying the Environment

```bash
git clone https://github.com/universal-recovery-engine/ure.git
cd ure

go version
go mod tidy -e || true   # Only if checking dependencies
go vet ./...
CGO_ENABLED=0 go build -trimpath -o bin/ure ./cmd/ure
./bin/ure version
```

On Windows PowerShell:

```powershell
git clone https://github.com/universal-recovery-engine/ure.git
Set-Location ure
$env:CGO_ENABLED = "0"
go vet ./...
go build -trimpath -o bin\ure.exe .\cmd\ure
.\bin\ure.exe version
```

## SDK Setup

```bash
# Python (zero mandatory runtime dependencies)
python3 -m unittest discover -s sdks/python/tests -v

# TypeScript / Node.js
cd sdks/typescript && npm ci && npm run build && npm test && cd ../..

# PHP
cd sdks/php && composer validate --strict && composer install && composer test && cd ../..
```

## Recommended Local Pre-Commit Checks

1. `gofmt -l cmd internal pkg` (returns empty output).
2. `go vet ./...`.
3. `go test ./...`.
4. Confirm no secrets (`ed25519.key`, `api.token`, `.ure/`) are staged in `git status`.
5. Confirm any change to CLI flags, exit codes (`0..7`), REST routes, or MCP tools matches [`docs/13-design/protocol-specification.md`](../13-design/protocol-specification.md).

## See Also

- [Building](building.md)
- [Testing](testing.md)
- [CONTRIBUTING.md](../../CONTRIBUTING.md)
