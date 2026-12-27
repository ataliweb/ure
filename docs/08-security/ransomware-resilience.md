# Ransomware Resilience

Ransomware attacks follow a predictable kill chain: **encrypt working data in place** -> **drive file entropy toward ~8.0 bits/byte** -> **delete or expire backups** -> **erase audit evidence**. URE disrupts multiple stages of that kill chain while remaining completely honest about what requires off-host immutability.

## Multi-Layer Defense Against Ransomware

```mermaid
flowchart TB
    ATTACK["Ransomware / Rogue Encryption Attempt"]
    L1["Layer 1: Shannon Entropy-Spike Tripwire (ΔH) & --max-deleted"]
    L2["Layer 2: Local WORM Locks (--worm-hours) & Retention Floor"]
    L3["Layer 3: Immutable Globs & Manual Recovery Approval"]
    L4["Layer 4: Signed Manifests (Ed25519) & Hash-Chained Audit"]
    L5["Layer 5: Off-Host S3 Object Lock (COMPLIANCE) + External KEK"]

    ATTACK --> L1 --> L2 --> L3 --> L4 --> L5
```

## 1. Shannon Entropy-Spike (`ΔH`) Anomaly Detection

Encrypted or compressed payloads maximize byte randomness toward `8.0` bits/byte, whereas source code, JSON/YAML configs, SQL dumps, and logs typically sit around `3.5–5.5` bits/byte.

URE computes Shannon entropy:

```text
H(X) = -sum(p_i * log2(p_i))   for byte values i in 0..255
```

When comparing checkpoints (`ure checkpoint diff`), enforcing retention policy (`ure policy set --max-entropy-delta <float>`), or guarding autonomous agents (`ure agent guard --max-entropy-delta <float>`):
- Large upward entropy jumps (`ΔH > threshold`) signal anomalous mass encryption or binary overwrite.
- `ure agent guard` reverts unauthorized mutations automatically and exits with code **`5`** (`ERR_POLICY`).
- With `max_entropy_delta` set, `ure gc` and `ure checkpoint prune` refuse to run when the live data or the newest checkpoint looks encrypted, so it cannot push known-good checkpoints out of the retention window. Files that ransomware **renamed** while encrypting are compared too.
- Without that policy value nothing is checked: set it.

### Tuning Entropy Thresholds Honestly

- Legitimate compressed assets (`.png`, `.zip`, `.zst`, `.parquet`, ML model weights) have high baseline entropy (`~7.5–8.0`), so their `ΔH` relative to their *prior* version is low unless newly created.
- Exclude transient build/archive directories if bulk zip creation triggers false positives, and tune `--max-entropy-delta` against normal commit/deploy diffs before enabling strict auto-revert in production.

## 2. Local WORM Retention Locks (`--worm-hours`)

```bash
ure checkpoint create \
  --label "immutable-daily" \
  --sign-key ./.ure/keys/ed25519.key \
  --worm-hours 168
```

Locked checkpoints cannot be deleted through `ure checkpoint delete` or HTTP `DELETE /v1/checkpoints/{id}` until `worm_retain_until` passes (exit code **`5`**, `ERR_WORM_LOCKED`), and `ure gc` preserves every referenced chunk.

## 3. Off-Host Immutability (The Mandatory Root-Compromise Control)

**Critical truth**: If ransomware gains local `root` or Windows `SYSTEM`/`Administrator` privileges, it can bypass any local lockfile, run `rm -rf .ure`, and rewrite `metadata.db`.

Therefore, follow the **3-2-1-1-0 rule** for ransomware resilience:
- **3** copies of critical data (live + local `.ure` + off-host replica)
- **2** storage tiers/domains (local disk + S3-compatible object storage)
- **1** off-site / air-gapped copy
- **1** immutable copy (**S3 Object Lock in `COMPLIANCE` mode** with append-only IAM creds denying `s3:DeleteObject`)
- **0** unverified errors (validated continuously via `ure checkpoint verify` and `ure recovery rehearsal`)

## 4. Incident Response Checklist

1. **Isolate** the infected host immediately from the network (prevent lateral movement to backups/S3 creds).
2. **Preserve** `<storage>/journal/` and export `<storage>` audit log (`ure audit export`) before touching files.
3. **Verify** the latest clean off-host checkpoint (`ure checkpoint verify <id> --pub-key <trusted-pub>`).
4. **Rehearse** restoration in an isolated clean sandbox host (`ure recovery rehearsal <id>`).
5. **Restore** onto freshly provisioned, uncompromised infrastructure—never trust binaries or OS kernels from the compromised host.
