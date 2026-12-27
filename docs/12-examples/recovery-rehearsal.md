# Example: Automated Recovery Rehearsal & RTO Audit

This example schedules a zero-touch **Recovery Rehearsal** script that proves the latest checkpoint decrypts, passes integrity verification, restores cleanly into an isolated sandbox, and meets your target RTO budget—without touching live files.

## Rehearsal Script (`rehearse-latest.sh`)

```bash
#!/usr/bin/env bash
set -euo pipefail

export URE_STORAGE="${URE_STORAGE:-./.ure}"
TARGET_RTO_MS="${TARGET_RTO_MS:-5000}"

latest_id="$(ure checkpoint list --json | python3 -c '
import json, sys
data = json.load(sys.stdin)
items = data if isinstance(data, list) else data.get("checkpoints", [])
if not items:
    raise SystemExit("No checkpoints found")
print(items[0]["id"])
')"

echo "Rehearsing checkpoint: ${latest_id}"

report="$(ure recovery rehearsal "${latest_id}" --json)"
echo "${report}" > "rehearsal-${latest_id}.json"

python3 - "${report}" "${TARGET_RTO_MS}" <<'EOF'
import json, sys

report = json.loads(sys.argv[1])
budget = int(sys.argv[2])
duration = int(report["measured_rto_ms"])
valid = report["passed"]

if not valid:
    raise SystemExit("FAIL: Rehearsal reported invalid integrity/state!")
if duration > budget:
    raise SystemExit(f"WARN/FAIL: Rehearsal duration {duration}ms exceeded RTO budget {budget}ms")

print(f"PASS: Rehearsal verified in {duration}ms (budget: {budget}ms)")
EOF
```

`ure checkpoint list` returns the newest checkpoint first.

## Inspecting Restored Files Manually

Use `--keep-sandbox` during audits or manual spot-checks:

```bash
ure recovery rehearsal "${latest_id}" --keep-sandbox
```

Remember to delete the printed temporary sandbox directory after inspection so disk headroom stays healthy.

## Integrating SQLite Integrity Into Rehearsals

```bash
ure recovery rehearsal "${latest_id}" --health-sqlite ./data/app.db --json
```

Passing `--health-sqlite` verifies `PRAGMA integrity_check` inside the rehearsal run before declaring recovery readiness.
