# Troubleshooting Guide

Diagnose common URE failures rapidly using exact exit codes (`0..7`), `ure status`, and `ure doctor`.

## Diagnostic First Steps

```bash
ure status
ure doctor
ure audit verify
ure history --limit 10
```

## Symptom-to-Resolution Reference

### Exit Code `7` — `ERR_LOCKED` (Workspace Lock Contention)
- **Cause**: Another mutating `ure` CLI/daemon/MCP call holds `<storage>/workspace.lock`, OR a previous process died with `SIGKILL` leaving a stale lockfile.
- **Check**: Inspect `<storage>/workspace.lock` for the recorded `pid` and timestamp, and check whether that PID is still running (`ps -p <pid>` on Linux/macOS, `Get-Process -Id <pid>` on Windows).
- **Fix**:
  - If the process **is alive**: Wait and retry with jittered backoff.
  - If the process **is dead**: Run `ure doctor --heal` to inspect incomplete journals and safely remove the stale lock. **Never** delete `workspace.lock` while another writer is running.

### Interrupted Recovery / Pending WAIJ Journals
- **Symptom**: `ure status` reports pending/incomplete operations in `<storage>/journal/`.
- **Fix**: Run `ure doctor` first to inspect each journal state and its pinned `pre_recovery_checkpoint_id`. Then run:
  ```bash
  ure doctor --heal
  ```
  `--heal` cleans orphaned staging trees safely or rolls targets back to the pinned baseline checkpoint.

### Exit Code `4` — `ERR_INTEGRITY` / `ERR_SIGNATURE` / `ERR_CRYPTO`
- **Sub-case A — Wrong Passphrase / Key File**: Confirm `URE_PASSPHRASE` or `URE_MASTER_KEY_FILE` matches the key active when the workspace was initialized.
- **Sub-case B — Signature Mismatch**: Confirm `--pub-key` corresponds to the `ed25519.key` used to sign the manifest.
- **Sub-case C — Corrupt / Bit-Flipped Chunk or Missing Object**: Run `ure checkpoint verify <id> --json` to identify the failing digest. Restore the damaged chunk from your off-host S3 replica or recover from an earlier verified checkpoint. **Do not** ignore exit code `4`.

### Exit Code `5` — `ERR_POLICY` / `ERR_APPROVAL_REQUIRED` / `ERR_WORM_LOCKED`
- **Approval missing**: Pass `--approve` (or `"approve": true` in REST/MCP) when `--require-approval=true` is active.
- **WORM lock active**: Wait until `worm_until` expires (`ure checkpoint inspect <id>`). WORM locks cannot be bypassed via CLI flags.
- **Rate limit hit**: Check `ure history` against `max_recoveries_per_hour` (`ure policy show`). Investigate *why* automated rollbacks are looping before raising the limit.
- **Entropy delta / deny-glob hit (`ure agent guard`)**: Inspect `ure checkpoint diff <baseline_id> working` to see which files violated policy.

### Exit Code `6` — `ERR_HEALTH_CHECK_FAILED`
- **Meaning**: Target swap succeeded, a post-recovery probe (`--health-http`, `--health-tcp`, or `--health-sqlite`) failed, and URE **automatically rolled back** to `pre_recovery_checkpoint_id`.
- **Fix**: Confirm your application/service actually starts on the probed port/URL (note: recovery swaps files—it doesn't automatically restart external daemons unless your wrapper script does). For SQLite, inspect `PRAGMA integrity_check` error messages.

### Windows: "Access is denied" or Sharing Violation During Swap
- **Cause**: An active process (app server, SQLite reader, editor, or antivirus real-time scanner) holds an exclusive handle on a target file.
- **Fix**: Stop or quiesce writers before running `ure recovery execute`. Retry recovery cleanly after handles close.

### `ure serve`: HTTP `401 Unauthorized`
- **Cause**: Missing or mismatched `Authorization: Bearer <token>` header.
- **Fix**: Confirm client uses the active `URE_API_TOKEN` or freshly read contents of `<storage>/api.token` (without trailing newline mismatch).

### `ure mcp serve`: Host Fails to Parse JSON-RPC Stream
- **Cause**: A wrapper script echoed banners onto `stdout`.
- **Fix**: Invoke `ure mcp serve` directly (never through noisy shell profiles); verify `stdout` carries exclusively JSON-RPC 2.0 payloads.

### Disk Full During Checkpoint or Staging
- **Fix**: Run `ure gc --dry-run` to check reclaimable space, delete expired unlocked checkpoints, run `ure gc`, or move `<storage>` onto a larger volume (preferably same mount as target).
