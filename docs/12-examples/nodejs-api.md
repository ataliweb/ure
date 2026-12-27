# Example: Node.js / TypeScript API With `ure serve`

This example demonstrates pairing a Node.js API service with a loopback `ure serve` daemon so administrative configuration reloads run inside crash-safe recovery checkpoints without spawning CLI subprocesses per request.

## 1. Start the Loopback URE Daemon

```bash
mkdir -p node-ure-demo/config
echo '{"rateLimit":100,"maintenance":false}' > node-ure-demo/config/api.json
cd node-ure-demo

ure init --storage ./.ure --hash sha256 --compression zstd
ure resource add --id api-config --kind directory --path ./config

export URE_API_TOKEN="$(openssl rand -hex 32)"
ure serve --addr 127.0.0.1:8420 --token-env URE_API_TOKEN
```

## 2. Admin Reload Handler (`admin-reload.ts`)

```typescript
import { writeFile } from "node:fs/promises";
import { RecoveryEngine } from "@universal-recovery-engine/sdk";

const engine = new RecoveryEngine({
  endpoint: "http://127.0.0.1:8420",
  apiToken: process.env.URE_API_TOKEN,
});

export async function updateApiConfig(nextConfig: Record<string, unknown>): Promise<string> {
  // 1. Seal pre-change checkpoint
  const chk = await engine.checkpoint("before-api-config-reload", {
    tags: { component: "node-api" },
  });

  // 2. Write candidate config
  await writeFile("./config/api.json", JSON.stringify(nextConfig, null, 2), "utf8");

  // 3. Rehearse & probe API liveness; revert on failure
  try {
    const res = await fetch("http://127.0.0.1:3000/healthz");
    if (!res.ok) {
      throw new Error(`Health check returned HTTP ${res.status}`);
    }
    return chk.id;
  } catch (err) {
    await engine.recover(chk.id, {
      approve: true,
      healthChecks: [{ kind: "http", target: "http://127.0.0.1:3000/healthz" }],
    });
    throw err;
  }
}
```

## 3. Verify Security Boundary

Confirm unauthenticated requests fail cleanly:

```bash
# Public liveness probe -> 200 {"ok":true}
curl -i http://127.0.0.1:8420/v1/healthz

# Missing Bearer token -> 401 Unauthorized
curl -i http://127.0.0.1:8420/v1/checkpoints
```

## 4. Operational Notes

- Keep `ure serve` bound to `127.0.0.1:8420`.
- Monitor `GET /v1/metrics` in Prometheus using the same Bearer token.
- Call `await engine.verifyAudit()` during nightly compliance checks.
