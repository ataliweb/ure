# Universal Recovery Engine (URE) — TypeScript / Node.js SDK

Zero-dependency TypeScript/Node.js 20+ SDK for **Universal Recovery Engine (URE)**.

- Uses strictly erasable TypeScript syntax runnable **directly with zero build step** on Node.js 24+ (and Node.js 22.6+ via `--experimental-strip-types`).
- Supports `npm run build` (`tsc`) when targeting Node.js 20 LTS.
- Dual transport:
  - **CLI JSON-IPC** (default when `endpoint` is omitted): resolves `binaryPath`, `URE_BINARY`, `./bin/ure(.exe)`, or `PATH`, executes via `execFile` (no shell invocation), and maps exit codes `0..7` to typed exceptions.
  - **HTTP REST v1 Daemon** (when `endpoint` is set): authenticates via `Authorization: Bearer <token>` from `apiToken`, `URE_API_TOKEN`, or `<storage>/api.token`.

## Quick Start

```js
import { RecoveryEngine, AgentSandbox } from "./sdks/typescript/src/index.ts";

const engine = new RecoveryEngine({ storage: "./.ure" });
await engine.initialize();
await engine.registerResource({ id: "config", kind: "directory", path: "./config" });

await engine.withTransaction("deploy-v2", async (tx) => {
  await tx.addCompensation({
    name: "undo-webhook",
    kind: "http",
    target: "http://127.0.0.1:9000/rollback",
  });
  const report = await engine.verify(tx.checkpointId);
  if (!report.valid) {
    throw new Error("Baseline verification failed");
  }
});

const sandbox = new AgentSandbox(engine, { denyGlobs: ["secrets/**"], maxDeleted: 0 });
await sandbox.run("refactor-step", async () => {
  // Autonomous changes are auto-reverted if an error is thrown or policy is breached.
});

await engine.close();
```

## Running Tests

```bash
cd sdks/typescript
npm test   # set URE_BINARY to include the tests against a real engine
```
