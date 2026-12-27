# CLI Commands Guide

This guide organizes every `ure` command by operational workflow with practical examples. For the exhaustive single-page flag lookup table, see [`docs/11-reference/cli-reference.md`](../11-reference/cli-reference.md).

## Workspace & Key Management

```bash
# Initialize workspace (defaults: sha256, cipher=none, compression=zstd)
ure init --storage ./.ure --hash sha256 --cipher none --compression zstd --retain-count 20

# Initialize encrypted workspace with BLAKE2b-256 + XChaCha20-Poly1305
export URE_PASSPHRASE="replace-with-strong-passphrase"
ure init --storage ./.ure --hash blake2b-256 --cipher xchacha20-poly1305 --compression zstd

# Inspect workspace status, lock state, counts, and pending journals
ure status
ure status --json

# Generate Ed25519 signing keypair
ure keygen --out-dir ./.ure/keys

# Print version & build metadata
ure version
```

## Resource Management

```bash
# Register a directory excluding build/cache artifacts
ure resource add --id app-config --kind directory --path ./config --exclude "*.tmp" --exclude "*.bak"

# Register a single file
ure resource add --id env-template --kind file --path ./deploy/settings.yaml

# Register a SQLite database
ure resource add --id app-db --kind sqlite --path ./data/app.db

# Register a PostgreSQL database (DSN stored carefully; redacted in logs)
ure resource add --id main-pg --kind postgres --path ./pg-logical --dsn "postgres://app:secret@127.0.0.1:5432/appdb?sslmode=disable"

# List and remove resources
ure resource list
ure resource remove app-config
```

## Checkpoint Lifecycle & Garbage Collection

```bash
# Capture a signed, WORM-locked checkpoint
ure checkpoint create \
  --label "pre-deploy-2.4" \
  --tag env=prod \
  --tag ticket=OPS-104 \
  --sign-key ./.ure/keys/ed25519.key \
  --worm-hours 48

# Capture an incremental lineage checkpoint
ure checkpoint create --label "post-config-tweak" --parent <parent-id>

# List, inspect, diff, verify, tag, and delete
ure checkpoint list
ure checkpoint inspect <id>
ure checkpoint diff <base-id> working
ure checkpoint diff <base-id> <target-id>
ure checkpoint verify <id> --pub-key ./.ure/keys/ed25519.pub
ure checkpoint tag <id> approved=true release=2.4.0
ure checkpoint delete <id> --yes

# Apply the retention policy, then free the space
ure checkpoint prune --dry-run
ure checkpoint prune --yes

# Capture only some resources
ure checkpoint create --label "config-only" --resource app-config

# Preview and run mark-and-sweep CAS garbage collection
ure gc --dry-run
ure gc
```

## Recovery & Rehearsal

```bash
# Dry-run plan (no live mutation)
ure recovery plan <id>

# Zero-touch isolated rehearsal (adds --keep-sandbox to inspect restored tree)
ure recovery rehearsal <id> --health-sqlite ./data/app.db
ure recovery rehearsal <id> --keep-sandbox

# Crash-safe two-phase recovery with post-swap health probes
ure recovery execute <id> \
  --approve \
  --health-http http://127.0.0.1:8080/health \
  --health-tcp 127.0.0.1:8080 \
  --health-sqlite ./data/app.db

# Inspect operation history
ure history --limit 25
```

## Distributed Sagas (Transactions)

```bash
ure tx begin --label "upgrade-billing" --idempotency-key "billing-$(date +%Y%m%d-%H%M%S)"  # a new key for every attempt
ure tx compensate <tx-id> --name "revert-webhook" --kind http --target "http://127.0.0.1:9000/undo" --method POST --payload '{"op":"billing"}'
ure tx compensate <tx-id> --name "remove-lock" --kind file_delete --target "./config/upgrade.lock"
ure tx compensate <tx-id> --name "disable-flag" --kind sql --target "sqlite:./data/app.db" --payload "UPDATE flags SET enabled = 0 WHERE name = 'billing'"
ure tx list
ure tx commit <tx-id>
# Or roll back baseline + reverse-order compensations:
ure tx abort <tx-id> --approve
```

## Policy, Guardrails & Ransomware Controls

```bash
ure policy show
ure policy set \
  --require-approval=true \
  --max-recoveries-per-hour 5 \
  --retain-count 30 \
  --retain-max-age-hours 720 \
  --require-signed=true \
  --max-entropy-delta 1.5 \
  --immutable-glob "secrets/**" \
  --immutable-glob "*.pem"
ure policy set --clear-immutable-globs   # remove all globs again
```

## Autonomous AI Agent Guard & MCP Server

```bash
# Wrap an agent command with deterministic blast-radius & entropy guardrails
ure agent guard \
  --label "agent-refactor-77" \
  --deny-glob ".env*" \
  --deny-glob "secrets/**" \
  --max-deleted 5 \
  --max-entropy-delta 1.2 \
  --auto-revert=true \
  -- python3 agent_runner.py

# Start stdio Model Context Protocol JSON-RPC 2.0 server
ure mcp serve
```

## Audit Ledger, Diagnostics & HTTP Daemon

```bash
ure audit list --limit 50
ure audit verify
ure audit export --out audit.jsonl

# Diagnose and reconcile interrupted WAIJ journals
ure doctor
ure doctor --heal

# Start loopback HTTP REST v1 daemon
ure serve --addr 127.0.0.1:8420 --token-env URE_API_TOKEN

# With TLS (mandatory when binding outside loopback)
ure serve --addr 0.0.0.0:8420 --token-env URE_API_TOKEN --tls-cert /etc/ure/tls.crt --tls-key /etc/ure/tls.key
```
