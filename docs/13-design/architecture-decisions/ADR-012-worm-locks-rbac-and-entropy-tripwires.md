# ADR-012: WORM Locks, Policy Guardrails, and Entropy Tripwires

- **Status**: Accepted
- **Date**: 2026-12-27
- **Deciders**: URE Architecture Maintainers

## Context

Conventional backup tools assume the calling operator or agent is benign. Today, two high-velocity failure modes break that assumption:
1. **Ransomware** encrypting live files (driving Shannon entropy toward `~8.0` bits/byte) and purging recent backups so recovery becomes impossible.
2. **Autonomous AI coding agents** executing bulk edits, deleting critical directories, or touching secrets (`.env`, `*.pem`) at machine speed.

Listing ransomware in a threat model without concrete local immutability, blast-radius enforcement, and anomaly tripwires leaves a fatal gap.

## Decision

Embed **deterministic, zero-LLM-dependency defense-in-depth controls** directly inside URE Core:

1. **Per-Checkpoint Local WORM Retention Locks (`--worm-hours <int>`)**: Blocks `checkpoint delete` and HTTP `DELETE /v1/checkpoints/{id}` until `worm_retain_until` expires, returning exit code `5` (`ERR_WORM_LOCKED`). `ure gc` unconditionally preserves referenced chunks.
2. **Policy-as-Code Controls (`ure policy set` / `PUT /v1/policy`)**:
   - `--require-approval=true`: Demands explicit `--approve` / `"approve": true` for recovery execution and `tx abort`.
   - `--max-recoveries-per-hour <n>`: Blocks runaway rollback loops.
   - `--require-signed=true`: Mandates verified Ed25519 `.sig` manifests.
   - `--retain-count <n>` & `--retain-max-age-hours <n>`: Retention floors.
   - `--immutable-glob <glob>...`: Protected path patterns.
   - `--max-entropy-delta <float>`: Flags anomalous Shannon entropy jumps (`ΔH`) and freezes destructive retention pruning.
3. **Agent Guardrail Wrapper (`ure agent guard`)**: Captures baseline checkpoint before executing `<cmd> [args...]`, computes blast radius (`--deny-glob`, `--max-deleted`, `--max-entropy-delta`), auto-reverts violations when `--auto-revert=true`, audits the breach, and exits `5` (`ERR_POLICY`).
4. **Off-Host S3 Object Lock Architecture**: Explicitly pair local controls with off-host replication of encrypted CAS chunks to S3-compatible buckets using **Object Lock (`COMPLIANCE` mode)** to defend against OS `root`/`SYSTEM` compromise.
5. **Hash-Chained Audit Ledger (`audit`)**: Records policy mutations, WORM blocks, agent breaches, and recovery executions in a tamper-evident SHA-256 chain (`ure audit verify`).

## Alternatives Considered

- **Calling an LLM to classify whether agent changes look "safe"**: Rejected—probabilistic, slow, non-deterministic, network-dependent, and vulnerable to prompt injection.
- **Relying solely on OS `chmod 444` read-only bits**: Weak against same-user processes and scripts; application-level WORM locks + audit records + off-host S3 Object Lock provide layered enforcement.

## Consequences

### Positive
- Zero-LLM, sub-second deterministic protection against accidental deletions, runaway agents, and unprivileged ransomware.
- Honest boundary acknowledging that local `root`/`SYSTEM` defense requires off-host S3 Object Lock (`COMPLIANCE` mode).

### Negative
- Legitimate high-entropy asset workflows (bulk compressed archives/ML weights) require thoughtful `--exclude` rules and tuned `--max-entropy-delta` thresholds to avoid false positives.
- Local WORM locks prevent even legitimate operators from reclaiming locked disk space early until `worm_retain_until` expires.
