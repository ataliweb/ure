# AI Agent MCP Integration & Autonomous Sandbox Guard

Universal Recovery Engine (URE) ships a built-in **zero-LLM JSON-RPC 2.0 Model Context Protocol (MCP) server** (`ure mcp serve`) and a deterministic **OS-level agent guardrail runner** (`ure agent guard`).

## 1. MCP Server Configuration

Copy [`mcp_config.json`](./mcp_config.json) into your MCP host configuration (adjust `"command"` to the full path of `ure` or `bin/ure.exe` if it is not yet on `PATH`):

- **Claude Code**: `~/.claude.json` or project `.mcp.json`
- **Antigravity**: MCP server settings panel (`mcp_config.json`)
- **Cursor**: `.cursor/mcp.json`

### Exposed MCP Tools

| Tool | Purpose |
|---|---|
| `ure_status` | Read workspace configuration, lock state, and counts |
| `ure_resource_list` | Inspect explicitly registered protected resources |
| `ure_resource_add` | Register a file, directory, SQLite, or PostgreSQL target |
| `ure_checkpoint_create` | Capture a pre-edit immutable Merkle-CDC checkpoint |
| `ure_checkpoint_list` | List available recovery points |
| `ure_checkpoint_diff` | Compute structural & Shannon entropy (`ΔH`) blast-radius diff |
| `ure_checkpoint_verify` | Cryptographically verify chunk digests & optional Ed25519 signature |
| `ure_recovery_plan` | Preview changes & conflicts without mutating live files |
| `ure_recovery_rehearsal` | Test restoration inside an isolated sandbox and measure RTO |
| `ure_recovery_execute` | Execute two-phase WAIJ atomic recovery |
| `ure_audit_verify` | Verify hash-chained tamper-evident audit ledger |

## 2. Wrapping Autonomous Coding Agents (`ure agent guard`)

Protect any CLI agent command with deterministic deny-globs, deletion caps, and entropy-spike tripwires:

```bash
# Initialize workspace and register project directory once
ure init --storage ./.ure
ure resource add --storage ./.ure --id workspace --kind directory --path ./src

# Execute an autonomous agent inside the guardrail sandbox
ure agent guard \
  --storage ./.ure \
  --label "agent-refactor-auth" \
  --deny-glob ".env*" \
  --deny-glob "secrets/**" \
  --max-deleted 2 \
  --max-entropy-delta 1.5 \
  --auto-revert=true \
  -- my-coding-agent "Refactor auth middleware"
```

If the agent deletes too many files, modifies denied paths, or produces an anomalous high-entropy write spike (typical of encryption/ransomware behavior), URE deterministically reverts the workspace to the pre-agent baseline checkpoint and exits with status code `5` (`ERR_POLICY`).

## 3. In-Process Python & TypeScript Guards

- **Python**: Use `AgentGuard`, `AsyncAgentGuard`, or `@recoverable_task(engine, deny_globs=[...])` from `ure.agent`.
- **TypeScript / Node.js**: Use `AgentSandbox` from `sdks/typescript/src/index.ts`.
