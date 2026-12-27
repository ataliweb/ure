# Authorization & Policy-as-Code Controls

Authentication verifies *who* is calling URE; **Policy-as-Code authorization** governs *what* mutations are allowed, how fast recoveries may happen, which paths are immutable, and whether manual sign-off or cryptographic signatures are mandatory.

## Viewing and Configuring Policy

```bash
# Inspect current policy posture
ure policy show
ure policy show --json

# Enforce hardened production policy
ure policy set \
  --require-approval=true \
  --max-recoveries-per-hour 3 \
  --retain-count 30 \
  --retain-max-age-hours 720 \
  --require-signed=true \
  --max-entropy-delta 1.5 \
  --immutable-glob "secrets/**" \
  --immutable-glob "*.key"
```

## Policy Enforcement Rules

| Policy Control | Violation Behavior | Exit Code |
| --- | --- | --- |
| `--require-approval=true` | Recovery (`recovery execute` / `tx abort`) without `--approve` (or `"approve": true` in REST/MCP) is rejected | `5` (`ERR_APPROVAL_REQUIRED`) |
| `--max-recoveries-per-hour <n>` | Blocks recovery loops / runaway automation exceeding `<n>` executions in a rolling hour | `5` (`ERR_POLICY`) |
| `--require-signed=true` | Refuses recovery from unsigned manifests or invalid Ed25519 `.sig` files | `4` / `5` |
| `--immutable-glob <glob>` | Flags/blocks modification or unauthorized recovery touches matching protected globs | `5` (`ERR_POLICY`) |
| `--retain-count <n>` / `--retain-max-age-hours <n>` | Governs retention protection against premature pruning | `5` (`ERR_POLICY`) |
| `--max-entropy-delta <float>` | Freezes/reverts anomalous high-entropy churn during agent guard / policy validation | `5` (`ERR_POLICY`) |
| Per-checkpoint `--worm-hours <n>` | Blocks `checkpoint delete` until lock expiry | `5` (`ERR_WORM_LOCKED`) |

## Operational Separation of Duties

Even though `ure` uses a single Bearer token in `v0.1.0` HTTP daemon mode (multi-principal RBAC roles are planned in `ROADMAP.md`), you can achieve strong **separation of duties** today via OS and key isolation:

1. **Signing key separation**: Keep `ed25519.key` on the trusted release/build host only; deploy only `ed25519.pub` to production runtime hosts with `--require-signed=true`.
2. **Audit sink separation**: Periodically export `ure audit export` to an append-only off-host SIEM or Object Lock bucket.
3. **S3 IAM separation**: Give hosts `s3:PutObject` + `s3:GetObject` while denying `s3:DeleteObject` and Object Lock bypass permissions.
4. **AI agent separation**: Expose `ure mcp serve` to agents while enabling `--require-approval=true` and `--immutable-glob` rules so autonomous agents cannot silently overwrite secrets or bypass approval gates.

## Auditing Policy Changes

Every `ure policy set` (and `PUT /v1/policy`) call appends an immutable entry to the hash-chained audit ledger (`audit_log`), allowing `ure audit verify` to flag unexpected policy weakening.
