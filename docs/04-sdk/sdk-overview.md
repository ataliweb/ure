# SDK Overview

Universal Recovery Engine (URE) ships four polyglot SDKs implementing one unified contract, shared terminology, dual-mode transport (CLI-IPC or HTTP REST v1), and deterministic error mapping matching exit codes `0..7`.

## Available SDKs

| Language | Package Path | Runtime Requirement | Entry Classes | Mandatory Third-Party Deps |
| --- | --- | --- | --- | --- |
| **Python** | `sdks/python/` | Python `3.10+` | `RecoveryEngine`, `AsyncRecoveryEngine` | None (stdlib only) |
| **TypeScript / Node.js** | `sdks/typescript/` | Node.js `20+` | `RecoveryEngine`, `TransactionScope` | None at runtime (Node `fetch` / `child_process`) |
| **PHP** | `sdks/php/` | PHP `8.1+` | `Ure\RecoveryEngine` (PSR-4) | None (stdlib JSON + proc/stream) |
| **Go** | `pkg/uresdk/` | Go `1.26+` | Native embedded / HTTP client | Same module (`github.com/universal-recovery-engine/ure`) |

## Dual-Mode Transport Architecture

Every SDK supports two interchangeable transports so teams can start zero-daemon locally and scale to a loopback service later without rewriting application logic:

```mermaid
flowchart LR
    APP["Application Code (Python / TS / PHP / Go)"]
    SDK["URE SDK Client"]
    IPC["Mode A: CLI-IPC (invokes ure --json subprocess)"]
    HTTP["Mode B: HTTP REST v1 (Authorization: Bearer <token>)"]
    CORE["URE Core Engine (<storage>)"]

    APP --> SDK
    SDK -->|"Local binary path"| IPC --> CORE
    SDK -->|"endpoint + token"| HTTP --> CORE
```

| Criterion | CLI-IPC Mode | HTTP REST v1 Mode |
| --- | --- | --- |
| **Setup** | Point to `ure` binary and `--storage` | Run `ure serve --addr 127.0.0.1:8420` |
| **Process lifecycle** | No background daemon needed | Persistent daemon; lower per-call process spawn overhead |
| **Auth boundary** | OS filesystem permissions | `Authorization: Bearer <token>` (`<storage>/api.token` or `URE_API_TOKEN`) |
| **Remote / sidecar** | Local host only | Same host loopback or TLS sidecar container |
| **High-frequency calls** | Suitable for deploys/migrations/scripts | Ideal for request-adjacent checkpoints & metrics scraping |

## Unified Core Method Surface

All SDKs expose equivalent semantics (adapted to language naming idioms: `snake_case` in Python, `camelCase` in TypeScript/PHP, `PascalCase` in Go):

| Operation | Python | TypeScript / Node.js | PHP | Underlying CLI / REST |
| --- | --- | --- | --- | --- |
| Initialize | `initialize()` | `initialize()` | `initialize()` | `ure init` |
| Register resource | `register_resource(...)` | `registerResource(...)` | `registerResource(...)` | `ure resource add` / `POST /v1/resources` |
| Remove resource | `unregister_resource(id)` | `unregisterResource(id)` | `unregisterResource($id)` | `ure resource remove` / `DELETE /v1/resources/{id}` |
| List resources | `list_resources()` | `listResources()` | `listResources()` | `ure resource list` / `GET /v1/resources` |
| Create checkpoint | `checkpoint(...)` | `checkpoint(...)` | `checkpoint(...)` | `ure checkpoint create` / `POST /v1/checkpoints` |
| List checkpoints | `list_checkpoints()` | `listCheckpoints()` | `listCheckpoints()` | `ure checkpoint list` / `GET /v1/checkpoints` |
| Inspect checkpoint | `inspect(id)` | `inspect(id)` | `inspect($id)` | `ure checkpoint inspect` / `GET /v1/checkpoints/{id}` |
| Diff states | `diff(base, target)` | `diff(base, target)` | `diff($base, $target)` | `ure checkpoint diff` / `GET /v1/checkpoints/{id}/diff/{target}` |
| Verify integrity | `verify(id)` | `verify(id)` | `verify($id)` | `ure checkpoint verify` / `POST /v1/checkpoints/{id}/verify` |
| Plan recovery | `plan_recovery(id)` | `planRecovery(id)` | `planRecovery($id)` | `ure recovery plan` / `POST /v1/recovery/plan` |
| Execute recovery | `recover(id, ...)` | `recover(id, ...)` | `recover($id, ...)` | `ure recovery execute` / `POST /v1/recovery/execute` |
| Rehearse recovery | `rehearsal(id, ...)` | `rehearsal(id, ...)` | `rehearsal($id, ...)` | `ure recovery rehearsal` / `POST /v1/recovery/rehearsal` |
| Begin Saga tx | `begin_transaction(...)` | `beginTransaction(...)` | `beginTransaction(...)` | `ure tx begin` / `POST /v1/transactions` |
| Verify audit | `verify_audit()` | `verifyAudit()` | `verifyAudit()` | `ure audit verify` / `GET /v1/audit/verify` |
| Health check | `health_check()` | `healthCheck()` | `healthCheck()` | `ure status` / `GET /v1/healthz` |
| Release handles | `close()` / context manager | `close()` | `close()` | Client cleanup |

## Worth Knowing

- **Idempotency keys**: Use a new one for each attempt. The key of a finished transaction is refused.
- **`prune()` deletes** unless you ask for a dry run.
- **`doctor()`** returns the report even when the workspace is unhealthy; look at `healthy`.
- **Setting the policy**: Fields left out or null stay as they are; an empty list clears `immutable_globs`.
- **Timeouts**: No SDK stops a call on its own, except PHP over HTTP after 3600 seconds.

## Go SDK

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/universal-recovery-engine/ure/pkg/uresdk"
)

func main() {
	ctx := context.Background()
	client, err := uresdk.InitLocal(ctx, uresdk.InitOptions{StorageDir: "./.ure"}) // OpenLocal for an existing one
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()

	if _, err := client.RegisterResource(ctx, uresdk.Resource{ID: "app-config", Kind: "directory", Path: "./config"}); err != nil {
		log.Fatal(err)
	}
	chk, err := client.CreateCheckpoint(ctx, uresdk.CheckpointRequest{Label: "before-upgrade"})
	if err != nil {
		log.Fatal(err)
	}
	rep, err := client.Rehearse(ctx, uresdk.RehearseRequest{CheckpointID: chk.ID})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(chk.ID, rep.Passed, rep.MeasuredRTOMS)
}
```

For a remote daemon use `uresdk.NewHTTPClient("http://127.0.0.1:8420", token)`. Failures are `*uresdk.Error` values (use `errors.As`) in both modes. Calls have no built-in timeout: pass a context with a deadline if you need one.

The Go client also has `DeleteCheckpoint`, `PruneCheckpoints`, `GC`, `Doctor`, `History`, `GetPolicy`, `SetPolicy`, `ListAudit` and the transaction methods `BeginTransaction`, `AddCompensation`, `CommitTransaction`, `AbortTransaction` and `ListTransactions`.

## Language Guides

- [Python SDK Guide](python.md)
- [TypeScript / Node.js SDK Guide](nodejs.md)
- [PHP SDK Guide](php.md)
- [SDK Consistency Contract](sdk-consistency.md)
- [SDK Error Handling](error-handling.md)
