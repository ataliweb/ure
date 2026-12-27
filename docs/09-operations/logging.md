# Logging & Audit Exports

URE separates **ephemeral operational logs** (errors and diagnostics; the daemon writes no access log) from the **cryptographically hash-chained audit ledger** (for compliance, forensics, and non-repudiation).

## Operational Logs

- Core engine emits structured logs using Go's `log/slog`.
- Controlled via `--verbose` / `-v` (enables debug detail) and `--quiet` / `-q` (suppresses human chatter).
- **Stream Separation Guarantee**:
  - In `--json` mode, operational logs route strictly to **`stderr`**, keeping `stdout` strictly valid JSON.
  - In `ure mcp serve`, operational logs route strictly to **`stderr`**, keeping `stdout` strictly valid JSON-RPC 2.0 frames.

## Automatic Secret Scrubbing

Before writing structured logs or audit export records, URE scrubs sensitive values matching common secret patterns:
- `Authorization: Bearer ...` headers and raw API tokens
- Database DSN passwords (`postgres://user:PASS@host/...` -> masked)
- Passphrase/key environment variables and sensitive key names (`password`, `token`, `secret`, `api_key`, `passphrase`)

*Reminder*: Scrubbing is defense-in-depth—still avoid placing raw secrets inside checkpoint `--label`, `--tag`, resource IDs, or filenames.

## Hash-Chained Audit Ledger

Inspect, verify, and export the immutable audit trail:

```bash
# View recent entries
ure audit list --limit 50
ure audit list --limit 50 --json

# Recompute full SHA-256 chain from genesis to head
ure audit verify

# Also detect entries cut off at the end, using a head hash stored elsewhere
ure audit verify --expect-head <entry_hash>

# Export newline-delimited JSON for SIEM ingestion / off-host archival
ure audit export --out /var/log/ure/audit-2026-12-27.jsonl
```

### Integrating With Log Shippers & SIEMs

Ship exported `audit.jsonl` files (via Vector, Fluent Bit, Filebeat, or S3 sync) to an **append-only external store**. Store the latest `entry_hash` externally: if an attacker ever compromises the local host and rewrites `metadata.db` from genesis, `ure audit verify --expect-head <hash>` exposes it. Without such an anchor, removed newest entries and a full rewrite go unnoticed.

## Log Retention Advice

- Rotate `ure serve` operational logs via `journald` / `logrotate` (`7–30 days`).
- Retain exported hash-chained `audit.jsonl` archives according to regulatory/internal compliance requirements (`1–7 years`).

## See Also

- [Monitoring](monitoring.md)
- [Integrity Engine](../03-architecture/integrity-engine.md)
