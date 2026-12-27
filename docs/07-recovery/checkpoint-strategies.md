# Checkpoint Strategies

Effective recovery balances **Recovery Point Objective (RPO)**, **storage overhead**, **capture latency**, and **ransomware blast-radius protection**. Because URE deduplicates globally using Gear-hash FastCDC, you can capture frequent checkpoints without full-copy storage bloat.

## Strategy Matrix

| Workload Profile | Trigger | Tagging Convention | WORM Lock | Signing |
| --- | --- | --- | --- | --- |
| **Pre-Deploy / Release** | Every release pipeline | `release=2.4`, `commit=<sha>` | `24–168 h` | Mandatory (`--sign-key`) |
| **Database Migration** | Immediately before DDL | `migration=042`, `db=main` | `72 h` | Mandatory |
| **AI Agent Session** | Before each task / tool run | `agent=<name>`, `task=<id>` | Optional (`1–12 h`) | Optional |
| **Scheduled Operational** | Hourly / daily timer | `tier=hourly|daily` | `168–720 h` for dailies | Recommended |
| **Auto-Safety Baseline** | Created automatically by `ure recovery execute` | Managed by WAIJ | None (pinned in journal) | Optional |

## Naming & Tagging Rules

1. **Zero Secrets in Labels/Tags**: Remember that `metadata.db` and manifest JSON fields are unencrypted metadata. Use opaque identifiers (`migration=042`, `ticket=OPS-91`), never tokens, emails, or passwords.
2. **Use Parent Lineage (`--parent`) for Logical Chains**: Linking sequential checkpoints (e.g., `pre-deploy` -> `post-config` -> `post-migrate`) clarifies audit ancestry and accelerates delta reviews with `ure checkpoint diff`.
3. **Separate Exclusion Lists Thoughtfully**: Exclude regenerable caches (`*.tmp`, `node_modules/**`, `.cache/**`) so entropy checks and storage budgets focus on high-value state.

## Coordinating Multi-Resource Snapshots

Register tightly coupled resources (for example, application config directory + SQLite DB) in the **same URE workspace**. A single `ure checkpoint create` snapshots them under one unified Merkle manifest—keeping configuration versions and schema versions aligned during rollback.

## Verifying Early & Often

Schedule automated `ure checkpoint verify` and `ure recovery rehearsal` runs on newly promoted release checkpoints rather than discovering corrupted chunks or forgotten `URE_PASSPHRASE` values during an outage.

## See Also

- [Incremental Recovery](incremental-recovery.md)
- [Retention & Garbage Collection](retention.md)
- [Recovery Rehearsal](recovery-rehearsal.md)
