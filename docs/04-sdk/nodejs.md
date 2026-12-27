# TypeScript / Node.js SDK (`sdks/typescript/`)

The URE TypeScript / Node.js SDK targets **Node.js 20+** using native `fetch` (for HTTP REST v1 transport) and `child_process` (for CLI-IPC transport), with full TypeScript type definitions and zero mandatory external runtime dependencies.

## Installation & Build

```bash
cd sdks/typescript
npm install
npm run build
npm test
```

## Quickstart (CLI-IPC Transport)

```typescript
import { RecoveryEngine } from "@universal-recovery-engine/sdk"; // or relative import from sdks/typescript/dist

async function main(): Promise<void> {
  const engine = new RecoveryEngine({
    storage: "./.ure",
    binaryPath: "/usr/local/bin/ure", // default: URE_BINARY, ./bin, then PATH
  });

  try {
    await engine.initialize({ hash: "sha256", compression: "zstd", retainCount: 20 });
    await engine.registerResource({
      id: "service-config",
      kind: "directory",
      path: "./config",
      exclude: ["*.tmp"],
    });

    const checkpoint = await engine.checkpoint("pre-release-2.0", {
      tags: { service: "api", env: "staging" },
    });

    const verification = await engine.verify(checkpoint.id);
    if (!verification.valid) {
      throw new Error(`Verification failed for ${checkpoint.id}`);
    }

    const rehearsal = await engine.rehearsal(checkpoint.id);
    console.log("Rehearsal verified:", rehearsal);
  } finally {
    await engine.close();
  }
}

main().catch((err) => {
  console.error(err);
  process.exit(1);
});
```

## HTTP REST v1 Transport Mode

```typescript
import { RecoveryEngine } from "@universal-recovery-engine/sdk";

const engine = new RecoveryEngine({
  endpoint: "http://127.0.0.1:8420",
  apiToken: process.env.URE_API_TOKEN,
});

const healthy = await engine.healthCheck();
const checkpoints = await engine.listCheckpoints();
const audit = await engine.verifyAudit();
console.log({ healthy, count: checkpoints.length, audit });
```

## Scoped Saga Transactions

```typescript
const tx = await engine.beginTransaction("api-migration-42", {
  idempotencyKey: `mig-42-${Date.now()}`, // new for every attempt
});

try {
  await tx.addCompensation({
    name: "revert-webhook-registration",
    kind: "http",
    target: "http://127.0.0.1:9000/webhooks/unregister",
    method: "POST",
    payload: { migration: 42 },
  });

  // Execute risky mutation here
  await applyMigration();

  await tx.commit();
} catch (err) {
  await tx.abort(true);
  throw err;
}
```

`engine.withTransaction(label, fn)` does the same for you: it commits when `fn` returns and aborts when it throws.

## Express / Fastify Integration Pattern

Keep `ure serve` running on `127.0.0.1:8420` rather than spawning a CLI subprocess inside hot HTTP request handlers. Trigger checkpoints only around administrative mutations, config reloads, or schema migrations—never on every read-only `GET`.

See the complete walkthrough in [`docs/12-examples/nodejs-api.md`](../12-examples/nodejs-api.md) and error taxonomy mapping in [Error Handling](error-handling.md).
