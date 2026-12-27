#!/usr/bin/env node
/**
 * Real-world URE TypeScript/Node.js SDK demo: API migration with blast-radius
 * diffing, isolated recovery rehearsal, and atomic rollback.
 *
 * Run from the repository root (Node.js 24+ natively, or Node 22.6+ with --experimental-strip-types):
 *   node examples/nodejs_api_migration/demo.mjs
 */

import assert from "node:assert/strict";
import { mkdir, mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

import { RecoveryEngine, resolveBinaryPath } from "../../sdks/typescript/src/index.ts";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const repoRoot = path.resolve(__dirname, "..", "..");

async function main() {
  const binary =
    process.env.URE_BINARY ||
    (await resolveBinaryPath(
      process.platform === "win32"
        ? path.join(repoRoot, "bin", "ure.exe")
        : path.join(repoRoot, "bin", "ure"),
    ).catch(() => resolveBinaryPath()));

  const tmp = await mkdtemp(path.join(os.tmpdir(), "ure-node-demo-"));
  const storage = path.join(tmp, ".ure");
  const apiDir = path.join(tmp, "api-schemas");
  await mkdir(apiDir, { recursive: true });

  const openapiPath = path.join(apiDir, "openapi.json");
  const routesPath = path.join(apiDir, "routes.json");
  const initialOpenApi = JSON.stringify({ openapi: "3.1.0", info: { version: "1.0.0" } }, null, 2) + "\n";
  const initialRoutes = JSON.stringify({ routes: ["/v1/users", "/v1/orders"] }, null, 2) + "\n";
  await writeFile(openapiPath, initialOpenApi, "utf-8");
  await writeFile(routesPath, initialRoutes, "utf-8");

  const engine = new RecoveryEngine({ storage, binaryPath: binary });
  try {
    console.log(`[1/6] Initializing URE workspace (${storage})`);
    await engine.initialize({ retainCount: 15 });
    await engine.registerResource({ id: "api-schemas", kind: "directory", path: apiDir });

    console.log("[2/6] Capturing pre-migration checkpoint");
    const baseline = await engine.checkpoint("pre-api-v2-migration", {
      tags: { service: "orders-api", stage: "pre-migration" },
    });
    console.log(`      Checkpoint ID: ${baseline.id}`);

    console.log("[3/6] Applying v2 schema migration and computing blast-radius diff");
    await writeFile(
      openapiPath,
      JSON.stringify({ openapi: "3.1.0", info: { version: "2.0.0-rc1" } }, null, 2) + "\n",
      "utf-8",
    );
    await writeFile(
      routesPath,
      JSON.stringify({ routes: ["/v2/users", "/v2/orders", "/v2/billing"] }, null, 2) + "\n",
      "utf-8",
    );
    const diff = await engine.diff(baseline.id, "working");
    console.log(
      `      Added=${diff.added.length} Modified=${diff.modified.length} Deleted=${diff.deleted.length} dH=${diff.entropyDelta.toFixed(4)}`,
    );

    console.log("[4/6] Running isolated recovery rehearsal (zero touch to live files)");
    const rehearsal = await engine.rehearsal(baseline.id);
    assert.equal(rehearsal.passed, true, "Rehearsal must pass before production rollback");
    console.log(`      Rehearsal passed=${rehearsal.passed} RTO=${rehearsal.rtoMs}ms`);

    console.log("[5/6] Executing atomic rollback back to baseline v1.0.0");
    const recovery = await engine.recover(baseline.id, { approve: true });
    console.log(`      Recovery status=${recovery.status} safetyCheckpoint=${recovery.safetyCheckpointId ?? "n/a"}`);
    assert.equal(await readFile(openapiPath, "utf-8"), initialOpenApi);
    assert.equal(await readFile(routesPath, "utf-8"), initialRoutes);

    console.log("[6/6] Verifying tamper-evident audit ledger");
    const audit = await engine.verifyAudit();
    assert.equal(audit.valid, true, "Audit ledger must verify cleanly");
    console.log(`      Audit valid=${audit.valid} entries=${audit.entryCount}`);
    console.log("SUCCESS: API migration rehearsal & rollback completed cleanly.");
  } finally {
    await engine.close();
    await rm(tmp, { recursive: true, force: true });
  }
}

main().catch((err) => {
  console.error("Demo failed:", err);
  process.exit(1);
});
