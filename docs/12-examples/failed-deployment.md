# Example: Recovering From a Failed Production Deployment

Walk through a realistic deployment failure—including **automatic health-probe rollback** (exit code `6`) and final recovery verification.

## Scenario

1. Service `v1.0` runs cleanly with `./config/service.json`.
2. A deploy script captures a signed pre-deploy checkpoint (`pre-v2.0`), verifies it, and applies `v2.0` configs.
3. `v2.0` breaks startup health checks.
4. Recovery rolls back safely—and we also demonstrate what happens if recovery *itself* points at a failing health endpoint!

## Step 1: Capture Signed Pre-Deploy Checkpoint

```bash
ure policy set --require-approval=true --require-signed=true --max-recoveries-per-hour 5
chk_id="$(ure checkpoint create \
  --label "pre-v2.0" \
  --tag release=1.0 \
  --sign-key ./.ure/keys/ed25519.key \
  --worm-hours 24 \
  --json | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')"

ure checkpoint verify "${chk_id}" --pub-key ./.ure/keys/ed25519.pub
```

## Step 2: Simulate Deployment Without `--approve` (Policy Gate Check)

If an automated script forgets `--approve`:

```bash
ure recovery execute "${chk_id}"
echo "Exit code: $?" # 5 (ERR_APPROVAL_REQUIRED)
```

Live targets remain completely untouched.

## Step 3: Trigger Failed Post-Recovery Health Probe (Auto-Rollback Drill)

```bash
ure recovery execute "${chk_id}" \
  --approve \
  --health-http http://127.0.0.1:59999/healthz
echo "Exit code: $?" # 6 (ERR_HEALTH_CHECK_FAILED)
```

What happened?
1. WAIJ pinned `pre_recovery_checkpoint_id`.
2. Staged, verified, and swapped `pre-v2.0`.
3. Probed `http://127.0.0.1:59999/healthz`, which failed.
4. Automatically reverted to `pre_recovery_checkpoint_id`, recorded `ROLLED_BACK` in the journal & audit ledger, and exited `6`.

## Step 4: Execute Clean Approved Recovery Against Healthy Endpoint

Once the service listens cleanly on `http://127.0.0.1:8080/healthz` (or running without probing a dead port prior to service start):

```bash
ure recovery plan "${chk_id}"
ure recovery execute "${chk_id}" --approve
ure checkpoint diff "${chk_id}" working
ure audit verify
```

## Step 5: Export Incident Evidence

```bash
ure history --limit 10 --json > incident-history.json
ure audit export --out incident-audit.jsonl
```
