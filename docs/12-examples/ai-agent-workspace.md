# Example: Containing an Autonomous AI Agent Workspace

This walkthrough demonstrates protecting a software workspace from a rogue or hallucinating coding agent using both **`ure agent guard`** (hard wrapper) and **`ure mcp serve`** (cooperative MCP tools).

## Step 1: Prepare a Sample Repository Workspace

```bash
mkdir -p agent-sandbox/src agent-sandbox/config
echo "print('hello')" > agent-sandbox/src/main.py
echo "API_KEY=demo-placeholder" > agent-sandbox/config/.env
echo '{"feature":"stable"}' > agent-sandbox/config/app.json
cd agent-sandbox

ure init --storage ./.ure --hash sha256 --compression zstd
ure resource add --id src --kind directory --path ./src
ure resource add --id config --kind directory --path ./config
```

## Step 2: Run a Rogue Agent Under `ure agent guard`

Simulate an agent that touches a forbidden `.env` file and deletes source code (or writes high-entropy encrypted garbage):

```bash
ure agent guard \
  --label "agent-task-101" \
  --deny-glob ".env*" \
  --deny-glob "*.pem" \
  --max-deleted 1 \
  --max-entropy-delta 1.5 \
  --auto-revert=true \
  -- python3 -c "open('config/.env','w').write('OVERWRITTEN')"

echo "Exit code: $?"
cat config/.env
```

Expected behavior:
- URE snapshots baseline state before running the Python snippet.
- Post-run diff detects modification matching `--deny-glob ".env*"`.
- Because `--auto-revert=true`, URE executes two-phase recovery back to the baseline checkpoint, records the policy breach in the hash-chained audit ledger, and exits with code **`5`** (`ERR_POLICY`).
- `config/.env` still reads `API_KEY=demo-placeholder`.

## Step 3: Test Entropy-Spike Containment

Simulate ransomware-like high-entropy overwrite:

```bash
ure agent guard \
  --label "agent-entropy-test" \
  --max-entropy-delta 1.5 \
  --auto-revert=true \
  -- python3 -c "import os; open('src/main.py','wb').write(os.urandom(8192))"
```

Shannon entropy jumps from text (~4.0 bits/byte) toward ~8.0 bits/byte, tripping `--max-entropy-delta 1.5`, triggering auto-revert, and returning exit code **`5`**.

## Step 4: Connect an MCP-Compatible Agent Host

Add URE to your IDE / MCP client configuration:

```json
{
  "mcpServers": {
    "ure": {
      "command": "ure",
      "args": ["mcp", "serve", "--storage", "./.ure"]
    }
  }
}
```

The agent now has structured access to the 11 deterministic tools: `ure_status`, `ure_resource_list`, `ure_resource_add`, `ure_checkpoint_create`, `ure_checkpoint_list`, `ure_checkpoint_diff`, `ure_checkpoint_verify`, `ure_recovery_plan`, `ure_recovery_rehearsal`, `ure_recovery_execute`, and `ure_audit_verify`.

> **Reminder**: Always clear `URE_PASSPHRASE` and `URE_API_TOKEN` from child agent environments and pair `ure agent guard` with OS containers for network/syscall isolation.
