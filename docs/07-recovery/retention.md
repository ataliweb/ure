# Retention Policies, WORM Locks & Garbage Collection

Balancing finite disk budgets against compliance requirements and ransomware resistance requires disciplined separation between **policy retention rules**, **immutable WORM locks**, **checkpoint deletion**, and **CAS mark-and-sweep garbage collection**.

## Configuring Retention Policy

```bash
ure policy set \
  --retain-count 30 \
  --retain-max-age-hours 720 \
  --max-entropy-delta 1.5
```

Inspect active retention settings:

```bash
ure policy show --json
```

| Policy Field | Effect |
| --- | --- |
| `--retain-count <n>` | The newest `n` checkpoints are never pruned; `0` disables pruning |
| `--retain-max-age-hours <n>` | Checkpoints beyond that count are pruned once older than this; `0` = regardless of age |
| `--max-entropy-delta <float>` | Entropy-spike tripwire; `ure gc` and `ure checkpoint prune` refuse to run when the live data looks mass-encrypted |
| `--immutable-glob <glob>` | Recovery needs `--approve` to change a matching file; `agent guard` reports any change. `--clear-immutable-globs` removes them |

## WORM (Write-Once-Read-Many) Retention Locks

Apply a time-bound immutability lock directly when capturing critical checkpoints:

```bash
# Lock checkpoint for 7 days (168 hours)
ure checkpoint create --label "monthly-close" --worm-hours 168 --sign-key ./.ure/keys/ed25519.key
```

While `now < worm_retain_until`:
- `ure checkpoint delete <id> --yes` **fails closed with exit code `5` (`ERR_WORM_LOCKED`)**.
- HTTP `DELETE /v1/checkpoints/{id}` returns an error mapped to `ERR_WORM_LOCKED`.
- Chunks referenced by that locked checkpoint are **guaranteed preserved** during `ure gc`.

> **Honest Boundary**: Local WORM locks protect against bugs, accidental deletions, automated scripts, and unprivileged ransomware. For protection against `root`/`SYSTEM` adversaries who can delete `.ure/` directly, replicate chunks to an S3-compatible bucket with **Object Lock in `COMPLIANCE` mode** ([S3-Compatible Storage](../06-integrations/s3-compatible-storage.md)).

## Applying the Retention Policy

Nothing is deleted automatically. Run this from cron or a CI schedule:

```bash
ure checkpoint prune --dry-run   # what would go, and what is protected and why
ure checkpoint prune --yes
ure gc
```

Never pruned, whatever the policy says: WORM-locked checkpoints, baselines of open transactions, and checkpoints an unfinished recovery needs. If `max_entropy_delta` is set and the live data looks mass-encrypted, or this cannot be checked, `ure gc` and `ure checkpoint prune` refuse to run. Prune also compares each candidate with the newest checkpoint, so good old checkpoints are not deleted in favour of encrypted new ones. `--worm-hours` accepts 0 to 878400 (100 years).

## Safe Checkpoint Deletion

```bash
ure checkpoint delete <checkpoint_id> --yes
```

Deleting a checkpoint removes its manifest and metadata record—but does **not** immediately unlink shared chunks inside `<storage>/objects/`.

## Mark-and-Sweep Garbage Collection (`ure gc`)

Always preview first with `--dry-run`:

```bash
ure gc --dry-run
ure gc
```

GC execution invariants:
1. Acquires exclusive `<storage>/workspace.lock` (fails with exit code `7` if another writer is active).
2. **Mark phase**: Scans all surviving checkpoint manifests **and** all incomplete WAIJ journals / pinned `pre_recovery_checkpoint_id` records so active crash-recovery baselines can **never** lose their chunks.
3. **Sweep phase**: Deletes only unreferenced CAS chunk blobs inside `<storage>/objects/`.
4. Appends a hash-chained audit ledger record with the result.

## Operational Advice

- Never manually delete files inside `<storage>/objects/` or `<storage>/manifests/` with `rm`; always go through `ure checkpoint delete` and `ure gc`.
- Run `ure gc` after bulk expired checkpoint cleanup during low-I/O maintenance windows.
- Always run `ure audit verify` if retention policies change unexpectedly.
