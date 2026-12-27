# TypeScript / Node.js SDK (`sdks/typescript/`)

The URE TypeScript / Node.js SDK targets **Node.js 20+** using native `fetch` (for HTTP REST v1 transport) and `child_process` (for CLI-IPC transport), with full TypeScript type definitions and zero mandatory external runtime dependencies.

## Installation & Build

```bash
cd sdks/typescript
npm ci
npm run build
npm test
```

## Quickstart (CLI-IPC Transport)

```typescript
import { RecoveryEngine } from "@ure/sdk"; // or relative import from sdks/typescript/dist

async function main(): Promise<void> {
  const engine = new RecoveryEngine({
    storage: "./.ure",
    binary: "ure",
  });

  try {
    await engine.initialize({ hash: "sha256", compression: "zstd", retainCount: 20 });
    await engine.registerResource({
      id: "service-config",
      kind: "directory",
      path: "./config",
      excludes: ["*.tmp"],
    });

    const checkpoint = await engine.checkpoint({
      label: "pre-release-2.0",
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
import { RecoveryEngine } from "@ure/sdk";

const engine = new RecoveryEngine({
  baseUrl: "http://127.0.0.1:8420",
  token: process.env.URE_API_TOKEN,
});

const healthy = await engine.healthCheck();
const checkpoints = await engine.listCheckpoints();
const audit = await engine.verifyAudit();
console.log({ healthy, count: checkpoints.length, audit });
```

## Scoped Saga Transactions

```typescript
const tx = await engine.beginTransaction({
  label: "api-migration-42",
  idempotencyKey: "mig-42",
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
  await tx.abort({ approve: true });
  throw err;
}
```

## Express / Fastify Integration Pattern

Keep `ure serve` running on `127.0.0.1:8420` rather than spawning a CLI subprocess inside hot HTTP request handlers. Trigger checkpoints only around administrative mutations, config reloads, or schema migrations—never on every read-only `GET`.

See the complete walkthrough in [`docs/12-examples/nodejs-api.md`](../12-examples/nodejs-api.md) and error taxonomy mapping in [Error Handling](error-handling.md).
