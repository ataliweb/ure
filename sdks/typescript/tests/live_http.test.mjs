// Runs the SDK against a real `ure serve`, so a field name the server does not know cannot go unnoticed.
import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import { existsSync } from "node:fs";
import { mkdir, mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import net from "node:net";
import os from "node:os";
import path from "node:path";
import { test } from "node:test";
import { fileURLToPath } from "node:url";

const here = path.dirname(fileURLToPath(import.meta.url));
const dist = path.join(here, "..", "dist", "index.js");
const major = Number.parseInt(process.versions.node, 10);
const { AgentSandbox, RecoveryEngine, UreError, UreHealthCheckError, UreIntegrityError, UreNotFoundError, UrePolicyError, UreValidationError } = await import(
  major >= 22 || !existsSync(dist) ? "../src/index.ts" : "../dist/index.js"
);
const binary = process.env.URE_BINARY;

async function freePort() {
  const srv = net.createServer().listen(0, "127.0.0.1");
  await new Promise((r) => srv.once("listening", r));
  const { port } = srv.address();
  await new Promise((r) => srv.close(r));
  return port;
}

test("HTTP transport speaks the server's language", { skip: binary ? false : "URE_BINARY not set" }, async () => {
  const tmp = await mkdtemp(path.join(os.tmpdir(), "ure-live-"));
  const storage = path.join(tmp, ".ure");
  const data = path.join(tmp, "data");
  await mkdir(data);
  await writeFile(path.join(data, "a.txt"), "v1");
  await writeFile(path.join(data, "skip.tmp"), "x");
  const keys = JSON.parse(
    execFileSync(binary, ["--storage", storage, "--json", "keygen", "--out-dir", path.join(tmp, "keys")], { encoding: "utf-8" }),
  );
  const addr = `127.0.0.1:${await freePort()}`;
  const server = spawn(binary, ["--storage", storage, "serve", "--init", "--addr", addr], { stdio: "ignore" });
  const engine = new RecoveryEngine({ endpoint: `http://${addr}`, storage });
  try {
    for (let i = 0; ; i++) {
      try {
        await engine.healthCheck();
        break;
      } catch (err) {
        if (i === 100) throw err;
        await new Promise((r) => setTimeout(r, 50));
      }
    }
    await engine.registerResource({ id: "d", kind: "directory", path: data, exclude: ["*.tmp"] });
    const chk = await engine.checkpoint("v1", { signKey: keys.private_key });
    assert.equal(chk.signed, true);
    assert.equal(chk.fileCount, 1, "exclude was ignored");
    assert.equal((await engine.verify(chk.id, { pubKey: keys.public_key })).signatureValid, true);
    await assert.rejects(engine.verify(chk.id, { pubKey: path.join(tmp, "none.pub") }), UreIntegrityError);
    await assert.rejects(engine.verify("chk-missing"), UreNotFoundError);

    await writeFile(path.join(data, "a.txt"), "v2");
    await assert.rejects(
      engine.recover(chk.id, {
        pubKey: keys.public_key,
        healthChecks: [{ kind: "http", target: `http://${addr}/v1/healthz`, expectedStatus: 204, timeoutSeconds: 2 }],
      }),
      /health/,
    );
    assert.equal(await readFile(path.join(data, "a.txt"), "utf-8"), "v2");
    await engine.recover(chk.id, {
      pubKey: keys.public_key,
      healthChecks: [{ kind: "http", target: `http://${addr}/v1/healthz`, expectedStatus: 200 }],
    });
    assert.equal(await readFile(path.join(data, "a.txt"), "utf-8"), "v1");

    const tx = await engine.beginTransaction("t");
    await tx.addCompensation({ name: "hook", kind: "http", target: `http://${addr}/v1/healthz`, method: "GET", payload: { id: 1 } });
    const aborted = await tx.abort();
    assert.equal(aborted.id, tx.id);
    assert.equal(aborted.status, "aborted");

    // A rollback that fails must reach the caller.
    await assert.rejects(
      engine.withTransaction("bad", async (t) => {
        await t.addCompensation({ name: "down", kind: "http", target: "http://127.0.0.1:1/" });
        throw new Error("boom");
      }),
      (err) => err instanceof UreError && /could not be rolled back/.test(err.message) && err.cause.message === "boom",
    );
    assert.equal((await engine.gc({ dryRun: true })).dry_run, true);
  } finally {
    server.kill();
    await new Promise((r) => server.once("exit", r));
    await rm(tmp, { recursive: true, force: true, maxRetries: 5 });
  }
});

async function checkFixedContract(engine, tmp) {
  const data = path.join(tmp, "data");
  const file = path.join(data, "a.txt");
  await mkdir(data);
  await writeFile(file, "v1");
  await engine.registerResource({ id: "d", kind: "directory", path: data });
  const chk = await engine.checkpoint("v1");
  const seen = await engine.inspect(chk.id);
  assert.deepEqual([seen.id, seen.fileCount, seen.merkleRoot], [chk.id, 1, chk.merkleRoot]);

  await writeFile(file, "v2");
  await writeFile(path.join(data, "new.txt"), "n");
  assert.deepEqual((await engine.planRecovery(chk.id)).actions, [
    { action: "delete", path: "new.txt" },
    { action: "restore", path: "a.txt" },
  ]);
  await assert.rejects(
    engine.recover(chk.id, { healthChecks: [{ kind: "tcp", target: "127.0.0.1:1" }] }),
    (err) => err instanceof UreHealthCheckError && err.details.report.rolled_back === true,
  );
  await assert.rejects(engine.deleteCheckpoint(chk.id, { yes: false }), UreValidationError);
  assert.equal((await engine.inspect(chk.id)).id, chk.id);
  await assert.rejects(engine.setPolicy({ require_aproval: true }), UreValidationError);
  await engine.setPolicy(await engine.getPolicy());

  const key = { idempotencyKey: "k" };
  await assert.rejects(engine.withTransaction("t", async () => { throw new Error("boom"); }, key), /boom/);
  await assert.rejects(engine.withTransaction("t", () => writeFile(file, "unprotected"), key), UreValidationError);
  assert.equal(await readFile(file, "utf-8"), "v2");

  const secret = path.join(data, "sub", "x.env");
  await assert.rejects(
    new AgentSandbox(engine, { denyGlobs: ["x.env"] }).run("g", async () => {
      await mkdir(path.dirname(secret));
      await writeFile(secret, "s");
    }),
    UrePolicyError,
  );
  assert.equal(existsSync(secret), false);
}

async function checkNewRoutes(engine, tmp) {
  for (const id of ["d", "o"]) {
    await mkdir(path.join(tmp, id));
    await writeFile(path.join(tmp, id, "f.txt"), id);
    await engine.registerResource({ id, kind: "directory", path: path.join(tmp, id) });
  }
  assert.equal((await engine.checkpoint("one", { resourceIds: ["o"] })).fileCount, 1);
  await assert.rejects(engine.checkpoint("none", { resourceIds: ["missing"] }), UreNotFoundError);

  assert.deepEqual((await engine.setPolicy({ immutable_globs: ["zz/*"] })).immutable_globs, ["zz/*"]);
  assert.ok(!(await engine.setPolicy({ immutable_globs: [] })).immutable_globs?.length);

  await engine.setPolicy({ retain_count: 1 });
  await engine.checkpoint("two");
  assert.equal((await engine.prune({ dryRun: true })).pruned.length, 1);
  assert.equal((await engine.listCheckpoints()).length, 2);
  assert.equal((await engine.prune()).pruned.length, 1);
  assert.equal((await engine.listCheckpoints()).length, 1);
  assert.equal((await engine.doctor()).healthy, true);
  assert.equal((await engine.doctor({ heal: true })).healthy, true);
}

for (const [name, check] of [["fixed contract", checkFixedContract], ["new routes", checkNewRoutes]]) {
  for (const mode of ["cli", "http"]) {
    test(`${name} (${mode})`, { skip: binary ? false : "URE_BINARY not set" }, async () => {
      const tmp = await mkdtemp(path.join(os.tmpdir(), "ure-live-"));
      const storage = path.join(tmp, ".ure");
      let server;
      try {
        let engine = new RecoveryEngine({ storage, binaryPath: binary });
        await engine.initialize();
        if (mode === "http") {
          const addr = `127.0.0.1:${await freePort()}`;
          server = spawn(binary, ["--storage", storage, "serve", "--addr", addr], { stdio: "ignore" });
          engine = new RecoveryEngine({ endpoint: `http://${addr}`, storage });
          for (let i = 0; ; i++) {
            try {
              await engine.healthCheck();
              break;
            } catch (err) {
              if (i === 100) throw err;
              await new Promise((r) => setTimeout(r, 50));
            }
          }
        }
        await check(engine, tmp);
      } finally {
        if (server) {
          server.kill();
          await new Promise((r) => server.once("exit", r));
        }
        await rm(tmp, { recursive: true, force: true, maxRetries: 5 });
      }
    });
  }
}

test("CLI transport returns large command output", { skip: binary ? false : "URE_BINARY not set" }, async () => {
  const tmp = await mkdtemp(path.join(os.tmpdir(), "ure-live-"));
  const engine = new RecoveryEngine({ storage: path.join(tmp, ".ure"), binaryPath: binary });
  try {
    await mkdir(path.join(tmp, "data"));
    await engine.initialize();
    await engine.registerResource({ id: "d", kind: "directory", path: path.join(tmp, "data") });
    const rep = await engine.agentGuard([process.execPath, "-e", "process.stdout.write('x'.repeat(34e6))"], "big");
    assert.equal(rep.command_stdout.length, 34e6);
  } finally {
    await rm(tmp, { recursive: true, force: true, maxRetries: 5 });
  }
});

test("CLI transport reports what it cannot do", { skip: binary ? false : "URE_BINARY not set" }, async () => {
  const tmp = await mkdtemp(path.join(os.tmpdir(), "ure-live-"));
  const engine = new RecoveryEngine({ storage: path.join(tmp, ".ure"), binaryPath: binary });
  try {
    await mkdir(path.join(tmp, "data"));
    await engine.initialize();
    await engine.registerResource({ id: "d", kind: "directory", path: path.join(tmp, "data") });
    await assert.rejects(
      engine.recover("x", { healthChecks: [{ kind: "http", target: "http://x", expectedStatus: 204 }] }),
      UreValidationError,
    );
    const failing = await engine.agentGuard([process.execPath, "-e", "process.exit(3)"], "exit-code");
    assert.equal(failing.command_exit_code, 3);
    const touch = "require('fs').writeFileSync(process.argv[1], 'x')";
    await assert.rejects(
      engine.agentGuard([process.execPath, "-e", touch, path.join(tmp, "data", "a.key")], "deny", { denyGlobs: ["*.key"] }),
      (err) => err.code === "ERR_POLICY" && err.details.reverted === true,
    );
    assert.equal(existsSync(path.join(tmp, "data", "a.key")), false);
  } finally {
    await rm(tmp, { recursive: true, force: true, maxRetries: 5 });
  }
});
