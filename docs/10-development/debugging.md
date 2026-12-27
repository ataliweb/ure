# Debugging Guide

Debugging a crash-only recovery engine requires inspecting state cleanly without destroying pending WAIJ journals, safety baselines, or audit evidence.

## Non-Destructive Inspection First

```bash
# Always capture state with --json and -v (verbose logs go to stderr)
ure -v status --json
ure -v doctor --json
ure history --limit 20 --json
ure audit list --limit 20 --json
```

Inspect pending journal records directly (read-only):

```bash
cat ./.ure/journal/<op_id>.json
```

Inspect active lockfile metadata:

```bash
cat ./.ure/workspace.lock
```

## Debugging With Delve (Go)

Build without `-s -w` symbol stripping:

```bash
CGO_ENABLED=0 go build -gcflags="all=-N -l" -o bin/ure-debug ./cmd/ure
dlv exec ./bin/ure-debug -- --storage /tmp/repro/.ure recovery execute <id> --approve
```

## Debugging `ure mcp serve` Protocol Framing

Remember: `stdout` carries strictly JSON-RPC 2.0 messages; debug logs go strictly to `stderr`. Test interactively by separating streams:

```bash
echo '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"debug","version":"0.1"}}}' \
  | ure mcp serve --storage ./.ure 2> mcp-stderr.log
```

Inspect `mcp-stderr.log` for any error diagnostics without corrupting JSON-RPC responses.

## Debugging HTTP REST v1 Calls

```bash
# Unauthenticated health probe
curl -i http://127.0.0.1:8420/v1/healthz

# Authenticated status call
curl -i http://127.0.0.1:8420/v1/status \
  -H "Authorization: Bearer ${URE_API_TOKEN}"
```

## Debugging SQLite Metadata (`metadata.db`)

Open `metadata.db` **strictly read-only** (`?mode=ro`) when inspecting externally so you never fight `workspace.lock` or corrupt WAL state:

```bash
sqlite3 "file:./.ure/metadata.db?mode=ro" ".tables"
```

## Common Pitfalls

- Running `rm -rf ./.ure/staging` before checking `ure doctor` discards diagnostic clues about partial extractions.
- Debugging encrypted workspaces without exporting `URE_PASSPHRASE` produces exit code `4` (`ERR_CRYPTO`), not a corrupt-disk bug.
