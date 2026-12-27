# Use Cases

Universal Recovery Engine (URE) fits anywhere deterministic state capture, cryptographic verification, and reversible change execution matter more than generic archival storage.

## 1. Autonomous AI Coding & Operations Agent Guardrails

**Problem**: An AI coding agent running refactoring, dependency upgrades, or shell scripts may delete critical directories, modify `.env` files, corrupt configs, or touch out-of-scope modules.

**How URE Helps**:
- Wrap any agent process with `ure agent guard --label "task-42" --deny-glob ".env" --max-deleted 5 --max-entropy-delta 1.5 --auto-revert=true -- <agent-cmd>`.
- Expose URE's deterministic tools over MCP (`ure mcp serve`) so agents can create checkpoints, inspect diffs, verify integrity, and run rehearsals before making destructive changes—without ever granting unrestricted shell-level backup erasure rights.
- See [`docs/06-integrations/ai-agents.md`](../06-integrations/ai-agents.md) and [`docs/12-examples/ai-agent-workspace.md`](../12-examples/ai-agent-workspace.md).

## 2. Database Schema Migrations & Pre-Release Cutovers

**Problem**: A failed migration leaves a SQLite database or PostgreSQL schema incompatible with the previous application binary, while application configuration files have already been rotated to v2 values.

**How URE Helps**:
- Register both the configuration directory and the database (`sqlite` or `postgres`) as explicit resources.
- For PostgreSQL, a snapshot restores rows and sequence values, not dropped or altered tables: keep down-migrations for schema changes.
- Seal a tagged, optionally WORM-locked checkpoint immediately before running the migration.
- Execute the migration inside a Saga transaction (`ure tx begin` / SDK context manager) with health probes asserting application readiness.
- If health checks fail post-recovery or migration throws, URE reverts both filesystem state and database state cleanly and records the event in the hash-chained audit ledger.
- See [`docs/12-examples/database-migration.md`](../12-examples/database-migration.md).

## 3. Application Self-Healing & Safe Upgrades

**Problem**: Embedded software, on-premise appliances, Python/Node.js/PHP web apps, and desktop tools must upgrade themselves safely at customer sites where no SRE is watching SSH.

**How URE Helps**:
- Embed `RecoveryEngine` / `AsyncRecoveryEngine` (Python), TypeScript SDK, PHP PSR-4 SDK, or Go `pkg/uresdk`.
- Wrap upgrade stages inside a recovery transaction (`tx`). If post-upgrade verification or HTTP/TCP health checks fail, the application rolls itself back atomically using the local `ure` binary or loopback `ure serve` daemon.
- See [`docs/04-sdk/sdk-overview.md`](../04-sdk/sdk-overview.md).

## 4. CI/CD Deployment Safety Gates

**Problem**: Deployment scripts frequently overwrite live configuration trees or stateful volumes before verifying that rollback artifacts are intact and restorable.

**How URE Helps**:
- Run `ure checkpoint create`, `ure checkpoint verify`, and `ure recovery rehearsal` directly inside pipeline steps using `--json` output and deterministic exit codes (`0..7`).
- Block deployments automatically if verification returns exit code `4` (`ERR_INTEGRITY`) or policy gates return exit code `5` (`ERR_POLICY`).
- See [`docs/06-integrations/ci-cd.md`](../06-integrations/ci-cd.md) and [`docs/12-examples/failed-deployment.md`](../12-examples/failed-deployment.md).

## 5. Multi-Step Distributed Workflows (Sagas)

**Problem**: An onboarding or release workflow writes local files, registers DNS/webhooks via HTTP, and inserts SQL records. Filesystem rollback alone cannot undo an external HTTP API call.

**How URE Helps**:
- Pair a baseline checkpoint with ordered compensating actions (`ure tx compensate --kind http|file_delete|sql`).
- On `tx abort`, URE restores local checkpointed resources and invokes registered compensations in reverse order with idempotency keys.
- See [`docs/07-recovery/compensating-transactions.md`](../07-recovery/compensating-transactions.md).

## 6. Continuous Disaster Recovery Drills & Compliance Audits

**Problem**: Compliance teams require empirical proof—not policy PDFs—that backups restore cleanly, signatures verify, audit trails have not been altered, and RTO targets are actually met.

**How URE Helps**:
- Schedule `ure recovery rehearsal <id>` against isolated sandboxes to produce measurable RTO and integrity verification reports.
- Run `ure audit verify` and `ure audit export --out audit.jsonl` to supply tamper-evident, hash-chained evidence of every checkpoint, policy update, and recovery execution.
- See [`docs/07-recovery/recovery-rehearsal.md`](../07-recovery/recovery-rehearsal.md).

## 7. Ransomware Tripwire & Local Workspace Hardening

**Problem**: Malware or a compromised developer tool silently encrypts project assets in place and attempts to purge recent snapshots so recovery fails.

**How URE Helps**:
- Protect critical checkpoints with `--worm-hours` retention locks and policy `immutable_globs`.
- Detect abnormal Shannon entropy spikes (`ΔH`) during agent/change monitoring via `--max-entropy-delta`, freezing automated pruning and triggering protective blocks (exit code `5`).
- Replicate encrypted CAS objects off-host to S3-compatible storage with Object Lock for resilience against root/SYSTEM host compromise.
- See [`docs/08-security/ransomware-resilience.md`](../08-security/ransomware-resilience.md).

## When URE Is Not the Right Tool

For scenarios where another specialized tool is better suited (e.g., full bare-metal disk imaging, high-frequency streaming DB CDC replication, or real-time distributed consensus), see [Non-Goals](non-goals.md).
