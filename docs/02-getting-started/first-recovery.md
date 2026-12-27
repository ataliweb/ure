# Your First Recovery

Continuing inside `ure-demo` from [Your First Checkpoint](first-checkpoint.md), your live `./config/app.json` is now modified to a broken `2.0.0-rc1` configuration (`max_retries: 0`, `strict_mode: false`). Let's restore it safely using URE's **Plan -> Rehearse -> Execute -> Verify** workflow.

## Step 1: Preview the Recovery Plan (Dry-Run)

Never execute recovery blind. Inspect the exact blast radius first:

```bash
ure recovery plan <checkpoint_id>
```

The recovery plan calculates:
- Files to be restored, overwritten, or deleted relative to current working state.
- Any conflicts against policy `immutable_globs`.
- Whether manual approval (`--approve`) or signature verification is required.
- Required staging disk space under `.ure/staging/<op_id>/`.
- Whether staging and target share the same filesystem mount (atomic rename vs. journaled copy).

## Step 2: Run an Isolated Recovery Rehearsal

Prove the checkpoint restores cleanly **without touching live `./config/`**:

```bash
ure recovery rehearsal <checkpoint_id>
```

Rehearsal performs:
1. Creates an ephemeral sandbox directory.
2. Verifies manifest integrity (and Ed25519 signature if present/required).
3. Streams, decrypts, decompresses, and verifies every FastCDC chunk into the sandbox.
4. Executes optional health probes (e.g., `--health-sqlite`).
5. Measures empirical recovery duration (RTO) and tears down the sandbox automatically (pass `--keep-sandbox` to inspect restored files manually).

## Step 3: Execute Crash-Safe Two-Phase Recovery

```bash
ure recovery execute <checkpoint_id> --approve
```

Behind the scenes, URE runs its WAIJ state machine:

```mermaid
sequenceDiagram
    participant Op as Operator / SDK
    participant URE as WAIJ Orchestrator
    participant J as journal/<op_id>.json
    participant S as staging/<op_id>/
    participant T as Live Targets (./config)

    Op->>URE: recovery execute <id> --approve
    URE->>J: Persist intent (INIT -> VALIDATING_POLICY)
    URE->>URE: Verify manifest & CAS chunks
    URE->>URE: Capture pre_recovery_checkpoint_id (safety baseline)
    URE->>S: Decrypt, decompress & hash-verify all chunks
    URE->>J: Record STAGED & VERIFIED
    URE->>T: Atomic swap verified files from staging
    URE->>URE: Run health probes (if configured)
    alt Health probes pass
        URE->>J: Mark COMMITTED
        URE-->>Op: Exit 0 (recovery report)
    else Health probe fails
        URE->>J: Transition to ROLLING_BACK
        URE->>T: Revert to pre_recovery_checkpoint_id
        URE->>J: Mark ROLLED_BACK
        URE-->>Op: Exit 6 (ERR_HEALTH_CHECK_FAILED)
    end
```

## Step 4: Verify Restored State & Audit Trail

```bash
cat ./config/app.json
ure checkpoint diff <checkpoint_id> working
ure history --limit 5
ure audit verify
```

`ure checkpoint diff <checkpoint_id> working` should report zero differences, and `ure history` shows both the auto-captured safety checkpoint and the committed recovery operation.

## Step 5: Test Automatic Rollback on Health Failure (Optional)

You can validate automatic rollback by supplying an unreachable HTTP health endpoint:

```bash
ure recovery execute <checkpoint_id> --approve --health-http http://127.0.0.1:59999/never-up
echo "Exit code: $?"
```

URE swaps the files, probes `http://127.0.0.1:59999/never-up`, detects failure, automatically rolls back to the pinned `pre_recovery_checkpoint_id`, and exits with code **`6`** (`ERR_HEALTH_CHECK_FAILED`).

## Recovery Interruption Drill

If a recovery process is killed mid-flight (`SIGKILL` / power loss), never manually delete `.ure/journal/` or `.ure/staging/`. Run:

```bash
ure doctor
ure doctor --heal
```

`ure doctor --heal` inspects every incomplete WAIJ journal record and deterministically finishes cleanup or reverts targets safely.

## Next Steps

- Explore [System Architecture](../03-architecture/system-architecture.md) for internals.
- Review [CLI Commands](../05-cli/commands.md) and [SDK Overview](../04-sdk/sdk-overview.md) to embed URE into your applications.
