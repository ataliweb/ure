# Testing & Verification Matrix

URE maintains strict engineering honesty: **never claim a feature is `COMPLETE` unless automated tests verify both its happy path and failure/adversarial paths**.

## Running Test Suites

### Go Core Engine

```bash
# Unit & integration tests
go test -v ./...

# Race detector (Linux/macOS or environments with C compiler for -race)
go test -race ./...

# Reproducible benchmarks with allocation stats
go test -bench=. -benchmem ./...
```

### PostgreSQL

The PostgreSQL tests are skipped unless `URE_TEST_POSTGRES_DSN` names a **disposable** database (URL form). They create and drop the schemas `ure_meta_it` and `ure_it`, and restore the tables of that database:

```bash
URE_TEST_POSTGRES_DSN='postgres://ure:ure@127.0.0.1:5432/ure?sslmode=disable' \
  go test -count=1 -p 1 -v ./internal/meta/ ./internal/resource/
```

### Polyglot SDKs

`make test-python`, `make test-node` and `make test-php` rebuild the binary and run one suite each. By hand:

```bash
# The SDK tests that need a server run against this binary; without it they are skipped.
CGO_ENABLED=0 go build -o bin/ure ./cmd/ure
export URE_BINARY="$PWD/bin/ure"

# Python
python3 -m unittest discover -s sdks/python/tests -v

# TypeScript / Node.js
cd sdks/typescript && npm ci && npm run build && npm test && cd ../..

# PHP
cd sdks/php && composer install && composer test && cd ../..
```

## Mandatory Six-Category Verification Matrix

| Category | Required Scenarios |
| --- | --- |
| **1. Unit Tests** | FastCDC boundary determinism & byte-shift resync, Merkle manifest canonical sorting & digest stability, Envelope AEAD round-trip (`aes-256-gcm` & `xchacha20-poly1305`), Ed25519 sign/verify, policy rules, Shannon entropy calculation, secret scrubber, hash-chained audit ledger |
| **2. Crash & Chaos Recovery Tests** | Fault injection across WAIJ states (`STAGING_ARTIFACTS`, `ATOMIC_SWAPPING`), failed post-recovery health probe triggering auto-rollback (exit `6`), `ure doctor --heal` reconciling interrupted journals without corrupting safety baselines |
| **3. Security Adversarial Tests** | `../../etc/passwd` path traversal manifest, symlink escape outside root, bit-flipped CAS chunk (exit `4`), swapped ciphertext AAD mismatch (exit `4`), forged Ed25519 signature (exit `4`), WORM-locked deletion attempt (exit `5`), unauthenticated HTTP request (`401`), entropy-spike tripwire (`ure agent guard` exit `5`) |
| **4. Concurrency Tests** | Parallel writers triggering `workspace.lock` contention (exit `7`), concurrent WAL readers alongside writer, concurrent HTTP REST requests |
| **5. Storage & DB Adapter Tests** | SQLite online backup + `PRAGMA integrity_check` verification/rehearsal, optional S3 SigV4 mock server PUT/GET/HEAD tests |
| **6. Polyglot SDK & MCP E2E Tests** | Live Python SDK tests, live TypeScript/Node.js SDK tests, live MCP JSON-RPC 2.0 `stdio` handshake + tool call verification against compiled `ure` binary |

## Writing Deterministic Tests

- Use `t.TempDir()` for isolated storage and target fixtures (auto-cleaned, zero repo pollution).
- Never rely on real wall-clock `time.Sleep` assumptions where deterministic polling or clock injection applies.
- Assert exact exit codes (`0..7`), not just non-zero error strings.
- For tests requiring `URE_PASSPHRASE` or `URE_API_TOKEN`, use `t.Setenv(...)` with synthetic test values—never real credentials.
