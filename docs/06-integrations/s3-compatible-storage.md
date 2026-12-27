# S3-Compatible Object Storage Integration

Because URE strictly separates **mutable metadata** (`metadata.db`) from **immutable content-addressed CAS chunks** (`objects/<algo>/<2hex>/<2hex>/<digest>`) and sealed manifests (`manifests/<checkpoint_id>.json`), off-host backup replication maps cleanly onto any S3-compatible object store:

- **Amazon S3**
- **MinIO** (self-hosted, air-gapped capable)
- **Cloudflare R2**
- **Ceph RGW**
- **Wasabi / Backblaze B2 S3 API**

## Why Off-Host S3 Replication Matters

Local WORM locks (`--worm-hours`) and `0600` file permissions defend against bugs, rogue AI agents, and unprivileged ransomware. They **cannot** defend against an attacker with OS `root` or `SYSTEM` privileges deleting `.ure/` directly.

Replicating **Envelope-AEAD-encrypted** CAS chunks and signed manifests to an S3-compatible bucket configured with **S3 Object Lock (`COMPLIANCE` mode)** closes that gap:

- Even a compromised host holding `PUT` credentials cannot delete or overwrite locked remote objects.
- Even a leaked bucket credential cannot read plaintext chunk data without the external KEK (`URE_PASSPHRASE` / `URE_MASTER_KEY_FILE`).

## Storing Objects Directly in S3

```bash
export URE_S3_ENDPOINT="https://s3.eu-central-1.amazonaws.com"
export URE_S3_REGION="eu-central-1"
export URE_S3_BUCKET="ure-vault-prod"
export URE_S3_ACCESS_KEY_ID="..." URE_S3_SECRET_ACCESS_KEY="..."
export URE_S3_OBJECT_LOCK_MODE="COMPLIANCE"   # optional
ure init --cipher aes-256-gcm
```

With these variables set, chunks go to the bucket instead of `<storage>/objects/`. With an Object Lock mode, a checkpoint created with `--worm-hours` also extends the lock of the chunks it reuses, and creation fails if the bucket refuses. **Manifests, signatures and metadata stay in `<storage>`**: copy them off-host as well, or the chunks cannot be assembled.

## Recommended Bucket Layout & Object Lock Policy

Mirror the canonical prefix structure directly:

```text
s3://ure-vault-prod/
├── objects/
│   └── sha256/<2hex>/<2hex>/<digest>       # Immutable, AEAD-encrypted chunks
├── manifests/
│   ├── <checkpoint_id>.json                # Sealed Merkle manifests
│   └── <checkpoint_id>.sig                 # Detached Ed25519 signatures
└── audit/
    └── audit-YYYY-MM-DD.jsonl              # Exported hash-chained audit logs
```

### Bucket Hardening Checklist

1. Enable **Versioning** and **S3 Object Lock** at bucket creation time.
2. Apply default retention in **`COMPLIANCE` mode** for critical production vaults (prevents even the bucket root account from shortening retention before expiry).
3. Assign the local host an **append-only IAM policy** (`s3:PutObject`, `s3:GetObject`, `s3:ListBucket`, and with Object Lock `s3:PutObjectRetention` and `s3:GetObjectRetention`—explicitly **deny** `s3:DeleteObject`, `s3:DeleteObjectVersion`, and `s3:PutBucketObjectLockConfiguration`).
4. Require **TLS (HTTPS)** and **SigV4** signing exclusively.

## Workflow Using Encrypted Workspaces (`v0.1.0`)

```bash
# 1. Initialize encrypted workspace with Ed25519 signing
export URE_PASSPHRASE="strong-external-passphrase"
ure init --storage ./.ure --hash sha256 --cipher aes-256-gcm --compression zstd
ure keygen --out-dir ./.ure/keys

# 2. Capture signed checkpoint
ure checkpoint create --label "nightly-prod" --sign-key ./.ure/keys/ed25519.key --worm-hours 168

# 3. Export tamper-evident audit ledger
ure audit export --out ./.ure/audit-export.jsonl

# 4. Sync immutable objects, manifests, and audit export to S3/MinIO using your S3 CLI or worker
# (Verify S3 Object Lock headers and run periodic isolated restore drills!)
```

> **Note on `v0.1.0` Status**: The S3 adapter is tested against a mock server, not a live provider. Run a full checkpoint, verify and rehearsal against a staging bucket with Object Lock enabled before production.

## Related Documents

- [Ransomware Resilience](../08-security/ransomware-resilience.md)
- [Backup Strategy](../09-operations/backup-strategy.md)
- [Disaster Recovery](../09-operations/disaster-recovery.md)
