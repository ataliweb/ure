# Secure Restoration

Restoring data from a backup or checkpoint is one of the highest-risk operations in systems engineering: malicious archives exploit path traversal ("Zip-Slip"), symlink escapes, executable script injection, and partial-write race conditions. URE enforces strict hardening throughout staging and swapping.

## Defensive Controls During Restoration

### 1. Strict Canonical Path Confinement

Every relative path inside a checkpoint manifest is normalized and checked against the target registered resource root:
- Rejects `..` parent traversal segments (e.g., `../../etc/passwd`).
- Rejects null bytes and invalid Windows reserved device names / drive-letter escapes.
- Verifies resolved destination path remains strictly beneath the registered resource root prefix.

### 2. Symlink Escape Rejection

Symlinks pointing outside the registered resource root are never followed during writing and never allowed to redirect restored file payloads outside target boundaries.

### 3. Zero Execution of Restored Artifacts

URE **never**:
- Executes restored binaries, shell scripts, hooks, or lifecycle scripts.
- Evaluates template expressions or shell commands embedded inside checkpoint manifest JSON.
- Loads health check commands from manifest data (health probes are strictly supplied via local CLI flags, HTTP API call, or operator configuration).

### 4. Verify-Before-Swap Isolation

```mermaid
flowchart LR
    CAS[("CAS Objects")] -->|"Decrypt + Decompress + Hash Check"| STAGE["<storage>/staging/<op_id>/"]
    STAGE -->|"Full Re-Hash + Confinement Check"| GATE{"All Files Valid?"}
    GATE -->|"No"| ABORT["Abort & Delete Staging (Exit 4 — Live Untouched!)"]
    GATE -->|"Yes"| SWAP["Atomic Swap into Registered Targets"]
```

Live target files are **never touched** if a single chunk is missing, corrupted, fails AEAD authentication, or violates path confinement.

### 5. Pre-Recovery Safety Pinning

By default, `ure recovery execute` captures and pins `pre_recovery_checkpoint_id` prior to swapping so post-recovery health failure automatically reverts cleanly (`--skip-safety` exists strictly for emergency low-disk rescue scenarios and is recorded in the audit ledger).

### 6. Least-Privilege Execution

Do not run `ure serve` or `ure recovery execute` as `root` / `Administrator` unless the registered resource itself requires privileged ownership (e.g., `/etc/nginx`). Scoped OS user accounts limit blast radius if a target path is misconfigured.

## Adversarial Test Coverage

These controls correspond directly to the adversarial test matrix in [`docs/10-development/testing.md`](../10-development/testing.md):
- `../../etc/passwd` traversal manifests
- Escaping symlink entries
- Single bit-flipped CAS chunks
- Forged manifest signatures
- Failed post-recovery health probe auto-rollback
