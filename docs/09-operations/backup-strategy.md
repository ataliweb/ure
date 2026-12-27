# Backup Strategy

URE complements—and organizes—your organization's broader backup strategy following the **3-2-1-1-0** principle.

## Tiered Retention Schedule Example

| Tier | Frequency | Retention | WORM Lock | Off-Host Replication | Verification |
| --- | --- | --- | --- | --- | --- |
| **Pre-Change** | Before every deploy / migration / AI agent task | Latest 30 checkpoints | `24 h` | Optional (mandatory for prod migrations) | `checkpoint verify` immediately |
| **Hourly** | Every hour (business hours / critical DBs) | `48 h` | `24 h` | Optional | Weekly sampled rehearsal |
| **Daily** | Once per day (UTC 02:00) | `30 days` | `168–720 h` | **Mandatory** (S3 Object Lock) | Automated `rehearsal` on latest daily |
| **Monthly** | 1st of month | `12 months` (or compliance term) | `>= 30 days` / bucket policy | **Mandatory** (`COMPLIANCE` mode) | Quarterly full clean-room DR drill |

## Backing Up URE Itself (Critical!)

Never forget the metadata and key material required to restore from cold storage:

| Artifact | Back Up Where? | Notes |
| --- | --- | --- |
| `objects/` (CAS blobs) | S3-compatible bucket with Object Lock | Immutable; sync incrementally |
| `manifests/*.json` & `.sig` | Same S3-compatible bucket | Needed to locate chunks and prove integrity |
| `metadata.db` | Consistent SQLite snapshot | **Required**: checkpoints cannot be listed or restored without it, and there is no command to rebuild it from manifests. Copy it while no `ure` process runs, or use an SQLite backup tool |
| `config.json` | Encrypted config store / S3 vault | **Required**: `hash`, `cipher`, `compression`, key salt and key check |
| `audit` exports | Separate SIEM / append-only log bucket (`ure audit export`) | Anchors head hash off-host |
| `ed25519.pub` | Public repo / release trust store | Safe to replicate broadly |
| `ed25519.key` & KEK (`URE_PASSPHRASE` / master key file) | **Separate offline vault / KMS** | **NEVER** store alongside the encrypted CAS bucket! |

## Pruning Cadence

1. Run `ure gc --dry-run` weekly to track reclaimable unreferenced chunk volume.
2. Apply the retention policy: `ure checkpoint prune --dry-run`, then `--yes`.
3. Execute `ure gc` during low-traffic maintenance windows.

## See Also

- [S3-Compatible Storage](../06-integrations/s3-compatible-storage.md)
- [Retention & Garbage Collection](../07-recovery/retention.md)
- [Disaster Recovery](disaster-recovery.md)
