# Coding Standards

These standards apply across the Go core engine, CLI, HTTP daemon, MCP server, and polyglot SDKs.

## Core Engineering Rules

1. **Zero-CGO Core**: Never import a dependency requiring CGO inside `cmd/ure`, `internal/`, or `pkg/uresdk/`. Verify builds succeed with `CGO_ENABLED=0`.
2. **Exact Error & Exit Code Fidelity**: Every returned error must map cleanly to one of the canonical exit codes (`0..7`) and structured codes (`ERR_INTERNAL`, `ERR_IO`, `ERR_INVALID_INPUT`, `ERR_CONFIG`, `ERR_NOT_FOUND`, `ERR_INTEGRITY`, `ERR_SIGNATURE`, `ERR_CRYPTO`, `ERR_POLICY`, `ERR_APPROVAL_REQUIRED`, `ERR_WORM_LOCKED`, `ERR_HEALTH_CHECK_FAILED`, `ERR_LOCKED`).
3. **No Silent Error Swallowing**: Never discard errors from `Close()` on write handles, `Sync()` (`fsync`), `Rename()`, or journal persistence.
4. **Atomic Writes Everywhere**: Persisting manifests, config files, journals, or chunks must follow: write temp file in same directory -> `Sync()` -> `Close()` -> atomic `Rename()`.
5. **Cryptographic Safety**:
   - Standard libraries & `golang.org/x/crypto` only.
   - Constant-time comparison (`crypto/subtle.ConstantTimeCompare`) for secrets/tokens.
   - Unique random nonces and AAD binding for AEAD objects.
6. **Path Confinement**: Validate relative paths and reject `..` traversal and escaping symlinks before writing any restored byte.
7. **Secret Scrubbing**: Route all operational logging through the scrubbed `slog` logger; never emit raw DSNs, tokens, or passphrases.
8. **Deterministic Serialization**: Sort slice outputs (`resource_id`, relative paths, tags) before hashing Merkle manifests or emitting JSON signatures.

## Go Conventions

- Format with `gofmt` / `goimports`.
- Pass `context.Context` as the first argument to I/O, DB, HTTP, and long-running functions.
- Wrap errors with `%w` preserving domain error inspection via `errors.Is` / `errors.As`.
- Avoid global mutable singletons; inject stores, clocks, and loggers explicitly.
- Keep `stdout` strictly clean for `--json` and `ure mcp serve` protocol output.

## Python / TypeScript / PHP SDK Conventions

- **Python**: `Python 3.10+`, type annotations everywhere, zero mandatory third-party runtime deps, `subprocess.run(..., shell=False)`.
- **TypeScript**: Strict `tsconfig.json`, explicit async error types, Node `child_process.execFile` (no shell interpolation), native `fetch`.
- **PHP**: `declare(strict_types=1);`, PSR-4 (`Ure\`), PSR-12 formatting, array-based `proc_open` (never `shell_exec` with interpolated user inputs).

## Documentation & Commit Conventions

- Follow Conventional Commits (`feat:`, `fix:`, `security:`, `docs:`, `test:`, `refactor:`, `perf:`, `chore:`).
- Never leave placeholder `TODO` stubs pretending a capability is implemented.
- Update `CHANGELOG.md`, protocol docs, and ADRs when contracts evolve.
