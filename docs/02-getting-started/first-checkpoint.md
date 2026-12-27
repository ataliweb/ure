# Your First Checkpoint

Continuing inside `ure-demo` from [Your First Project](first-project.md), this guide shows how to capture a signed checkpoint, inspect its Merkle manifest metadata, compute a live diff against the working directory, and cryptographically verify every chunk.

## Step 1: Capture a Baseline Checkpoint

```bash
ure checkpoint create \
  --label "baseline-v1" \
  --tag env=dev \
  --tag release=1.0.0 \
  --sign-key ./.ure/keys/ed25519.key \
  --worm-hours 24
```

Key flags used here:
- `--label`: Human-readable description (avoid secrets or PII; metadata is not encrypted).
- `--tag <k=v>`: Repeatable structured metadata tags.
- `--sign-key`: Produces a detached Ed25519 signature at `.ure/manifests/<checkpoint_id>.sig`.
- `--worm-hours 24`: Places a local Write-Once-Read-Many retention lock for 24 hours; deletion attempts fail with exit code `5` (`ERR_WORM_LOCKED`).

Pass `--json` to capture the generated checkpoint ID in scripts:

```bash
ure checkpoint create --label "baseline-v1" --json
```

## Step 2: List and Inspect Checkpoints

```bash
ure checkpoint list
ure checkpoint inspect <checkpoint_id>
```

Inspection displays:
- Checkpoint ID, parent ID (if incremental), label, tags, and creation timestamp.
- Hash algorithm (`sha256` or `blake2b-256`), compression (`zstd` or `none`), cipher (`none` / `aes-256-gcm` / `xchacha20-poly1305`).
- Signature presence and WORM lock expiration time.
- Registered resource snapshots, chunk counts, logical size vs. stored CAS size, and Merkle root digest.

## Step 3: Modify Working State & Compute a Structural Diff

Simulate a configuration change:

```bash
cat > ./config/app.json <<'EOF'
{
  "service": "billing-api",
  "version": "2.0.0-rc1",
  "max_retries": 0,
  "feature_flags": {
    "strict_mode": false
  }
}
EOF
```

Compare the checkpoint against live working files:

```bash
ure checkpoint diff <checkpoint_id> working
```

You can also compare two immutable checkpoints directly:

```bash
ure checkpoint create --label "rc1-config" --parent <checkpoint_id>
ure checkpoint diff <checkpoint_id> <rc1_checkpoint_id>
```

The diff reports added, modified, and deleted paths along with byte deltas and Shannon entropy changes (`ΔH`).

## Step 4: Verify Integrity & Signature End-to-End

```bash
ure checkpoint verify <checkpoint_id> --pub-key ./.ure/keys/ed25519.pub
```

Verification performs:
1. Canonical manifest JSON parsing and Merkle root recomputation.
2. Detached Ed25519 signature validation against `--pub-key`.
3. Retrieval, optional AEAD decryption, optional Zstd decompression, and full digest verification of every referenced FastCDC chunk in `.ure/objects/`.

If a single bit in any chunk or manifest is corrupted, the command exits with code `4` (`ERR_INTEGRITY` or `ERR_SIGNATURE`).

## Step 5: Verify the Hash-Chained Audit Ledger

Every checkpoint creation, tag and deletion is recorded (verifying and rehearsing change nothing and are not) in the append-only audit chain:

```bash
ure audit list --limit 10
ure audit verify
```

## Next Step

Proceed to [Your First Recovery](first-recovery.md) to plan, rehearse, and execute a crash-safe two-phase recovery back to `baseline-v1`.
