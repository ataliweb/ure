# Recovery Rehearsal

**An untested backup is an unverified assumption.** Recovery Rehearsal executes a complete, cryptographically verified restoration into an **isolated ephemeral sandbox**—never touching live production paths—so teams can empirically prove recoverability and measure real Recovery Time Objective (RTO).

## Running a Rehearsal

```bash
# Standard zero-touch rehearsal (auto-cleans sandbox afterwards)
ure recovery rehearsal <checkpoint_id>

# Keep the sandbox directory on disk for manual inspection
ure recovery rehearsal <checkpoint_id> --keep-sandbox

# Rehearse including database integrity & optional HTTP probe
ure recovery rehearsal <checkpoint_id> --health-sqlite ./data/app.db

# Machine-readable JSON output for CI/CD and compliance logs
ure recovery rehearsal <checkpoint_id> --json
```

## What Rehearsal Verifies

```mermaid
flowchart LR
    START["Start Rehearsal (<checkpoint_id>)"] --> MAN["1. Parse Manifest & Verify Merkle Root + Ed25519 Sig"]
    MAN --> SBX["2. Create Ephemeral Sandbox Dir"]
    SBX --> RESTORE["3. Stream, AEAD-Decrypt, Zstd-Decompress & Write Chunks"]
    RESTORE --> HASH["4. Re-Hash Every Restored File & Check Confinement"]
    HASH --> PROBE["5. Run Optional Probes (--health-sqlite / --health-http)"]
    PROBE --> CERT["6. Emit Rehearsal Report (Duration / RTO / Bytes / Status)"]
    CERT --> CLEAN{"--keep-sandbox?"}
    CLEAN -->|"No (default)"| RM["7. Delete Ephemeral Sandbox"]
    CLEAN -->|"Yes"| KEEP["7. Print Sandbox Path for Inspection"]
```

## Rehearsal Report Fields

The JSON output includes:
- `checkpoint_id`
- `passed` / `success` (boolean)
- `verified_files`, `sqlite_checks` & `total_bytes`
- `measured_rto_ms` (measured sandbox restore time — baseline RTO) & `throughput_mbps`
- `health_results` (when probes are supplied; `sqlite` and `file_hash` targets are checked inside the sandbox)
- `sandbox_path` (with `--keep-sandbox`) & `sandbox_cleaned`
- `certificate_hash`
- `error` (when it failed)

## Scheduling Continuous Rehearsals

Run rehearsal checks automatically after nightly or release checkpoints:

```bash
# Fail pipeline if exit code != 0 (e.g., exit 4 on corrupt chunk or wrong URE_PASSPHRASE)
ure recovery rehearsal "${chk_id}" --json > "rehearsal-${chk_id}.json"
```

Via HTTP REST v1:

```bash
curl -fsS -X POST http://127.0.0.1:8420/v1/recovery/rehearsal \
  -H "Authorization: Bearer ${URE_API_TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{"checkpoint_id":"<checkpoint_id>"}'
```

## Caveats & Realism Check

- Sandbox rehearsal measures **data extraction, decryption, decompression, integrity verification, and SQLite PRAGMA checks**. Total real-world outage RTO also includes DNS/load-balancer cutover, application startup time, cache warming, and the copy to the live disk.
- Remember to remove any manually retained `--keep-sandbox` directories once inspection is complete to free disk space.

## See Also

- [Recovery Rehearsal Example](../12-examples/recovery-rehearsal.md)
- [Disaster Recovery Runbook](../09-operations/disaster-recovery.md)
