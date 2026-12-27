# Disaster Recovery Runbook

This runbook handles worst-case failure scenarios: **complete host loss**, **corrupted local storage**, **compromised server (`root`/ransomware)**, and **double-fault quarantined recovery states**.

## Scenario 1: Interrupted Recovery (`SIGKILL` / Power Loss) on Surviving Host

1. Do **not** manually delete `.ure/journal/` or `.ure/staging/`.
2. Check host disk space (`df -h` / `Get-PSDrive`) and ensure `>= 1.2x` target recovery set is free.
3. Run diagnostics:
   ```bash
   ure status
   ure doctor
   ```
4. Reconcile deterministically:
   ```bash
   ure doctor --heal
   ```
5. Verify integrity and application health:
   ```bash
   ure audit verify
   ure checkpoint verify <last_good_checkpoint_id>
   ```

## Scenario 2: Complete Host Loss (Bare-Metal / Cloud VM Rebuild)

**Prerequisites retrieved from separate secure locations**:
- Off-host S3/MinIO read credentials (for encrypted `objects/`, `manifests/`, and `audit/`).
- External KEK (`URE_PASSPHRASE` or `URE_MASTER_KEY_FILE`) from your secret vault / offline escrow.
- Trusted Ed25519 public key (`ed25519.pub`).

**Steps**:
1. Provision a clean, hardened host matching target OS/architecture.
2. Install verified `ure` binary (`sha256sum -c checksums.txt`).
3. Download `config.json`, `manifests/`, `objects/`, and recent `metadata.db` snapshot (if present) into `/var/lib/ure/workspace`.
4. Inject `URE_PASSPHRASE` / `URE_MASTER_KEY_FILE` into environment.
5. Verify the target checkpoint end-to-end:
   ```bash
   ure --storage /var/lib/ure/workspace checkpoint verify <checkpoint_id> --pub-key /etc/ure/ed25519.pub
   ```
6. Rehearse restoration in an isolated sandbox first:
   ```bash
   ure --storage /var/lib/ure/workspace recovery rehearsal <checkpoint_id> --keep-sandbox
   ```
7. Inspect restored files in the sandbox path; then execute recovery into target registered paths:
   ```bash
   ure --storage /var/lib/ure/workspace recovery execute <checkpoint_id> --approve
   ```
8. Verify application services, run health probes, confirm `ure audit verify`, and cut over traffic/DNS.

## Scenario 3: `QUARANTINED` State (Double-Fault During Rollback)

If a health-probe rollback encounters a secondary failure (e.g., disk full or locked OS file handle), WAIJ transitions to `QUARANTINED` and preserves both `<storage>/journal/<op_id>.json` and the pinned `pre_recovery_checkpoint_id`:
1. Resolve the underlying OS blockage (free disk space, kill stuck file-handle holders, fix permissions).
2. Inspect `ure doctor` to confirm the pinned `pre_recovery_checkpoint_id`.
3. Re-run `ure doctor --heal` (or manually execute `ure recovery execute <pre_recovery_checkpoint_id> --approve` once storage is healthy).

## Scenario 4: Suspected Ransomware / Root Compromise

1. **Quarantine** the host—do not run recovery on the compromised OS kernel.
2. Use a clean rebuild host (Scenario 2) pulling from **S3 Object Lock (`COMPLIANCE`)**.
3. Rotate **every** credential formerly accessible on the compromised host (`URE_API_TOKEN`, DB passwords, TLS private keys, S3 IAM keys, and `ed25519.key` if present on host).
4. Compare the last off-host exported `audit.jsonl` head hash against the compromised host's ledger for forensic timeline reconstruction.

## Post-Incident Review Template

Record: incident timeline, checkpoint ID restored, empirical RTO vs. target RTO, empirical RPO vs. target RPO, `ure audit export` artifact hash, root cause, and preventative policy updates (`--worm-hours`, `--immutable-glob`, `--require-signed`, off-host sync frequency).
