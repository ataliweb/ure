# CLI Automation & Scripting

The `ure` CLI is built for deterministic CI/CD pipelines, cron/systemd timers, deployment wrappers, and shell automation.

## Automation Rules

1. **Always pass `--json`**: Structured JSON goes strictly to `stdout`; warnings and `--verbose` logs go to `stderr`.
2. **Branch on exact exit codes (`0..7`)**: Do not grep human prose messages.
3. **Never embed secrets in CLI flags that show up in `ps`**: Pass tokens via `URE_API_TOKEN` and passphrases via `URE_PASSPHRASE` or `URE_MASTER_KEY_FILE`.
4. **Always run `ure checkpoint verify` or `ure recovery rehearsal`** before destructive deployment steps.

## Bash Pre-Deploy Gate Script

```bash
#!/usr/bin/env bash
set -euo pipefail

export URE_STORAGE="${URE_STORAGE:-./.ure}"

chk_json="$(ure checkpoint create --label "pre-deploy-${GITHUB_SHA:-local}" --json)"
chk_id="$(echo "${chk_json}" | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')"

echo "Captured checkpoint: ${chk_id}"

if ! ure checkpoint verify "${chk_id}" --json > /dev/null; then
  rc=$?
  echo "Verification failed with exit code ${rc}" >&2
  exit "${rc}"
fi

if ! ure recovery rehearsal "${chk_id}" --json > /dev/null; then
  rc=$?
  echo "Rehearsal failed with exit code ${rc}" >&2
  exit "${rc}"
fi

echo "Safe to proceed with deployment (rollback baseline: ${chk_id})."
```

## Windows PowerShell 5.1 Automation Script

Remember: Windows PowerShell 5.1 does not support `&&` chaining; inspect `$LASTEXITCODE` directly:

```powershell
$ErrorActionPreference = "Stop"
$env:URE_STORAGE = ".\.ure"

$raw = ure checkpoint create --label "pre-deploy-win" --json
if ($LASTEXITCODE -ne 0) {
    throw "ure checkpoint create failed with exit code $LASTEXITCODE"
}
$chk = $raw | ConvertFrom-Json
Write-Host "Captured checkpoint: $($chk.id)"

ure checkpoint verify $chk.id --json | Out-Null
if ($LASTEXITCODE -eq 4) {
    throw "Integrity/signature failure (ERR_INTEGRITY / ERR_SIGNATURE)"
} elseif ($LASTEXITCODE -ne 0) {
    throw "Verification failed with exit code $LASTEXITCODE"
}

ure recovery rehearsal $chk.id --json | Out-Null
if ($LASTEXITCODE -ne 0) {
    throw "Rehearsal failed with exit code $LASTEXITCODE"
}
```

## Scheduled Audit & Garbage Collection Job

```bash
# Verify tamper-evident ledger and preview reclaimable chunks
ure audit verify --json
ure gc --dry-run --json
```

Only run destructive `ure gc` during low-contention maintenance windows—active checkpoints and WORM-locked snapshots are always preserved by the mark phase.

## Handling Exit Code `7` in Parallel Jobs

If multiple CI jobs share a single `<storage>`, serialize mutating jobs with a CI concurrency group or implement bounded backoff retries exclusively when exit code is `7` (`ERR_LOCKED`).
