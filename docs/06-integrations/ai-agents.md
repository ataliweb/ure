# AI Agents & Model Context Protocol (MCP) Integration

Autonomous AI coding agents, refactoring bots, and operational assistants execute destructive filesystem and database commands at machine speed. URE treats them as **untrusted high-velocity mutators** contained by **100% deterministic guardrails**—with **zero LLM calls** inside the safety path.

## Two Complementary Containment Layers

```mermaid
flowchart TB
    AGENT["Autonomous AI Agent / IDE Host"]

    subgraph LayerA["Layer A: Cooperative MCP Server (ure mcp serve)"]
        MCP["JSON-RPC 2.0 over stdio (11 deterministic tools)"]
    end

    subgraph LayerB["Layer B: Hard Wrapper (ure agent guard)"]
        PRE["1. Capture Baseline Checkpoint"]
        RUN["2. Run Agent Subprocess"]
        DIFF["3. Compute Blast-Radius & Shannon Entropy ΔH"]
        GATE{"Policy Breached?"}
        REV["4a. Auto-Revert to Baseline (Exit 5)"]
        OK["4b. Retain Changes & Log Audit"]
    end

    AGENT -->|"tools/call"| MCP
    AGENT -->|"Wrapped command"| PRE --> RUN --> DIFF --> GATE
    GATE -->|"Yes"| REV
    GATE -->|"No"| OK
```

## 1. Embedded MCP Server (`ure mcp serve`)

URE ships a built-in **Model Context Protocol (MCP)** JSON-RPC 2.0 server over `stdio`. Diagnostics never pollute `stdout`, ensuring clean interoperability with Antigravity, Cursor, and custom MCP hosts.

### Available MCP Tools (Exact v1 Contract)

| MCP Tool | Purpose | Mutating? |
| --- | --- | --- |
| `ure_status` | Workspace status, counts, lock state, pending journals | No |
| `ure_resource_list` | List registered explicit resources | No |
| `ure_resource_add` | Register a new resource (`id`, `kind`, `path`, optional excludes/dsn) | Yes |
| `ure_checkpoint_create` | Create a labeled/tagged snapshot before risky edits | Yes |
| `ure_checkpoint_list` | List available checkpoints | No |
| `ure_checkpoint_diff` | Compute structural & entropy diff (`base_id`, `target_id`; default `working`) | No |
| `ure_checkpoint_verify` | Deep Merkle + optional Ed25519 verification | No |
| `ure_recovery_plan` | Dry-run blast-radius plan without mutating targets | No |
| `ure_recovery_rehearsal` | Isolated sandbox restore verification & RTO check | No (live) |
| `ure_recovery_execute` | Crash-safe two-phase recovery (subject to policy & approval) | Yes |
| `ure_audit_verify` | Verify hash-chained audit ledger integrity | No |

`ure_recovery_execute` accepts `approve` and `skip_safety` only if you start the server with `ure mcp serve --allow-approve`. Without it, a policy with `require_approval=true` always needs a human, a recovery that changes files matching `immutable_globs` is refused, and `ure_resource_add` cannot point an existing ID at another path.

### Sample MCP Host Configuration

```json
{
  "mcpServers": {
    "ure": {
      "command": "/usr/local/bin/ure",
      "args": ["mcp", "serve", "--storage", "/path/to/project/.ure"]
    }
  }
}
```

On Windows, use the full escaped path to `ure.exe` (e.g., `"C:\\Tools\\URE\\ure.exe"`).

## 2. Agent Guardrail Wrapper (`ure agent guard`)

Wrap any agent CLI execution—even agents that ignore MCP entirely:

```bash
ure agent guard \
  --label "refactor-auth-module" \
  --deny-glob ".env*" \
  --deny-glob "secrets/**" \
  --deny-glob "*.pem" \
  --max-deleted 5 \
  --max-entropy-delta 1.5 \
  --auto-revert=true \
  -- python3 run_agent.py --task "refactor auth"
```

### What `ure agent guard` Enforces

1. Captures a baseline checkpoint before invoking `<cmd> [args...]`.
2. Runs the wrapped command and captures its exit status.
3. Diffs working state against the baseline checkpoint.
4. Evaluates deterministic blast-radius rules:
   - Touched any path matching `--deny-glob` (or policy `--immutable-glob`).
   - Deleted more than `--max-deleted` files.
   - Triggered a Shannon entropy spike exceeding `--max-entropy-delta` (potential encryption/binary corruption).
5. If violated and `--auto-revert=true`, executes safe recovery back to the baseline checkpoint, records the breach in the audit ledger, and exits with code **`5`** (`ERR_POLICY`).

The revert also works if the agent deleted a whole registered directory, planted a symlink pointing outside it, or if you press Ctrl+C. All `URE_*` variables are removed from the environment of the command. Processes it leaves behind are ended before the check, except in an interactive terminal on Unix.

Files you excluded with `--exclude` are not in the checkpoint. If one matches a deny glob and changes, that is reported as a violation, but it **cannot be reverted**. Do not exclude what you want to protect. Without a violation, the exit code of the wrapped command is passed on.

## Honest Security Reminder

`ure agent guard` protects **registered local resources** after execution; it is **not** a kernel sandbox or network firewall. Run untrusted AI agent processes inside containers, VMs, or unprivileged OS accounts with scoped network egress alongside URE.

## Related Documents

- [AI Agent Workspace Example](../12-examples/ai-agent-workspace.md)
- [Ransomware Resilience](../08-security/ransomware-resilience.md)
- [Non-Goals](../01-overview/non-goals.md)
