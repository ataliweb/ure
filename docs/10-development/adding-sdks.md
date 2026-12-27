# Adding a New Polyglot SDK

Adding support for another language (e.g., Java, C#/.NET, Ruby, Rust) requires zero changes to the URE Core Engine because every capability is exposed over the stable **CLI (`--json`, exit codes `0..7`)** and **HTTP REST v1 (`/v1/*`)** contracts.

## Minimum Conformance Checklist

1. **Zero-Daemon + Daemon Dual Transport**:
   - Mode A (CLI-IPC): Invokes `ure --storage <dir> --json ...` via safe `argv` array execution (`shell=false`), parsing `stdout` strictly as JSON.
   - Mode B (HTTP REST v1): Calls `/v1/...` with `Authorization: Bearer <token>` and optional TLS.
2. **Core Method Coverage**: Match [`docs/04-sdk/sdk-consistency.md`](../04-sdk/sdk-consistency.md):
   - `initialize`, `register_resource`, `unregister_resource`, `list_resources`
   - `checkpoint`, `list_checkpoints`, `inspect`, `diff`, `verify`
   - `plan_recovery`, `recover`, `rehearsal`
   - `begin_transaction` (`add_compensation`, `commit`, `abort`)
   - `health_check`, `verify_audit`, `close`
3. **Checkpoint vs. Transaction Separation**: Keep checkpoints immutable; model transactions as scoped objects supporting automatic abort on error where the language supports context managers / `IDisposable` / `defer`.
4. **Canonical Error Mapping**: Preserve exact exit codes `0..7` and structured `ERR_*` codes on raised exceptions/error values.
5. **Zero Heavy Runtime Dependencies**: Prefer standard library JSON/HTTP/process packages.
6. **Secret Safety**: Redact Bearer tokens and passphrases from exception strings and `toString()` / `repr()` outputs.

## Mandatory Live E2E Tests

Every SDK PR must execute end-to-end tests against a real compiled `ure` binary covering:
- `initialize` -> `register_resource` -> `checkpoint` -> `verify`
- `diff` against modified working tree
- `rehearsal` leaving live directory untouched
- `recover` restoring deleted/modified files
- Transaction commit and automatic/explicit abort with compensation execution
- Error propagation for exit codes `3` (not found), `4` (tampered chunk), and `5` (approval/WORM block)
- HTTP transport mode against live `ure serve` including `401` on bad token

See existing SDK implementations under `sdks/python/`, `sdks/typescript/`, `sdks/php/`, and `pkg/uresdk/` as canonical references.
