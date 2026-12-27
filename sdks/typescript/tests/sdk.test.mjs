import assert from "node:assert/strict";
import { existsSync } from "node:fs";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import http from "node:http";
import os from "node:os";
import path from "node:path";
import { after, before, describe, it } from "node:test";
import { fileURLToPath } from "node:url";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const repoRoot = path.resolve(__dirname, "..", "..", "..");
const nodeMajor = Number.parseInt(process.versions.node.split(".")[0] ?? "0", 10);
const sdkEntry =
  nodeMajor >= 22 || !existsSync(path.join(__dirname, "..", "dist", "index.js"))
    ? "../src/index.ts"
    : "../dist/index.js";

const {
  AgentSandbox,
  CliTransport,
  RecoveryEngine,
  UreError,
  UreHealthCheckError,
  UreIntegrityError,
  UreLockError,
  UreNotFoundError,
  UrePolicyError,
  UreValidationError,
  errorForExitCode,
} = await import(sdkEntry);

function findUreBinary() {
  if (process.env.URE_BINARY && existsSync(process.env.URE_BINARY)) {
    return process.env.URE_BINARY;
  }
  for (const rel of [path.join("bin", "ure.exe"), path.join("bin", "ure")]) {
    const candidate = path.join(repoRoot, rel);
    if (existsSync(candidate)) return candidate;
  }
  return null;
}

function createMockServer(token) {
  const state = {
    requests: [],
    resources: new Map(),
    checkpoints: new Map(),
    transactions: new Map(),
    compensations: new Map(),
    policy: { retain_count: 10, require_approval: false },
    forcedError: null,
    diffOverride: null,
    chkSeq: 0,
    txSeq: 0,
  };

  const server = http.createServer(async (req, res) => {
    const url = new URL(req.url ?? "/", "http://127.0.0.1");
    const method = req.method ?? "GET";
    const route = url.pathname;
    const chunks = [];
    for await (const chunk of req) chunks.push(chunk);
    const rawBody = Buffer.concat(chunks).toString("utf-8");
    const body = rawBody ? JSON.parse(rawBody) : null;
    const auth = req.headers.authorization ?? null;
    state.requests.push({ method, route, auth, body });

    const send = (status, payload) => {
      res.writeHead(status, { "Content-Type": "application/json" });
      res.end(JSON.stringify(payload));
    };

    if (route === "/v1/healthz" && method === "GET") {
      return send(200, { ok: true });
    }
    if (auth !== `Bearer ${token}`) {
      return send(401, {
        error: { code: "ERR_POLICY", message: "Unauthorized", exit_code: 5 },
      });
    }
    if (state.forcedError) {
      const { status, payload } = state.forcedError;
      state.forcedError = null;
      return send(status, payload);
    }

    if (route === "/v1/status" && method === "GET") {
      return send(200, { ok: true, version: "0.1.0", mode: "daemon" });
    }
    if (route === "/v1/resources") {
      if (method === "GET") {
        return send(200, { resources: [...state.resources.values()] });
      }
      if (method === "POST") {
        state.resources.set(body.id, body);
        return send(201, body);
      }
    }
    if (route.startsWith("/v1/resources/") && method === "DELETE") {
      const id = decodeURIComponent(route.slice("/v1/resources/".length));
      if (!state.resources.delete(id)) {
        return send(404, { error: "resource not found", code: "ERR_NOT_FOUND" });
      }
      return send(200, { deleted: id });
    }
    if (route === "/v1/checkpoints") {
      if (method === "GET") {
        return send(200, { checkpoints: [...state.checkpoints.values()] });
      }
      if (method === "POST") {
        state.chkSeq += 1;
        const id = `chk-${String(state.chkSeq).padStart(4, "0")}`;
        const rec = {
          id,
          label: body.label ?? "",
          tags: body.tags ?? {},
          parent_id: body.parent_id ?? null,
          merkle_root: `sha256:${String(state.chkSeq).padStart(64, "0")}`,
          file_count: 2,
          total_bytes: 256,
        };
        state.checkpoints.set(id, rec);
        return send(201, rec);
      }
    }
    if (route.startsWith("/v1/checkpoints/")) {
      const parts = route.slice("/v1/checkpoints/".length).split("/");
      const id = decodeURIComponent(parts[0]);
      if (parts.length === 1) {
        if (method === "GET") {
          const rec = state.checkpoints.get(id);
          return rec ? send(200, rec) : send(404, { error: "missing", exit_code: 3 });
        }
        if (method === "DELETE") {
          return state.checkpoints.delete(id)
            ? send(200, { deleted: id })
            : send(404, { error: "missing", exit_code: 3 });
        }
      }
      if (parts.length === 2 && parts[1] === "verify" && method === "POST") {
        return send(200, { valid: true, checkpoint_id: id, checked_chunks: 4, signature_valid: true });
      }
      if (parts.length === 3 && parts[1] === "diff" && method === "GET") {
        if (state.diffOverride) return send(200, state.diffOverride);
        return send(200, {
          base_id: id,
          target_id: decodeURIComponent(parts[2]),
          added: ["a.json"],
          modified: ["config.json"],
          deleted: [],
          entropy_delta: 0.08,
        });
      }
    }
    if (route === "/v1/gc" && method === "POST") {
      return send(200, { dry_run: body.dry_run, reclaimed_bytes: 1024 });
    }
    if (route === "/v1/history" && method === "GET") {
      return send(200, { history: [{ op: "checkpoint", id: "chk-0001" }] });
    }
    if (route === "/v1/recovery/plan" && method === "POST") {
      return send(200, {
        checkpoint_id: body.checkpoint_id,
        requires_approval: true,
        actions: [{ path: "config.json", action: "restore" }],
        conflicts: [],
      });
    }
    if (route === "/v1/recovery/execute" && method === "POST") {
      return send(200, {
        status: "COMMITTED",
        operation_id: "op-0001",
        checkpoint_id: body.checkpoint_id,
        safety_checkpoint_id: "chk-safe",
        rolled_back: false,
      });
    }
    if (route === "/v1/recovery/rehearsal" && method === "POST") {
      return send(200, {
        passed: true,
        checkpoint_id: body.checkpoint_id,
        rto_ms: 9.25,
        sandbox_path: body.keep_sandbox ? "/tmp/sbx-1" : null,
      });
    }
    if (route === "/v1/transactions") {
      if (method === "GET") {
        return send(200, { transactions: [...state.transactions.values()] });
      }
      if (method === "POST") {
        state.txSeq += 1;
        const id = `tx-${String(state.txSeq).padStart(4, "0")}`;
        const rec = {
          id,
          label: body.label ?? "",
          checkpoint_id: `chk-tx-${state.txSeq}`,
          status: "OPEN",
          idempotency_key: body.idempotency_key ?? null,
        };
        state.transactions.set(id, rec);
        state.compensations.set(id, []);
        return send(201, rec);
      }
    }
    if (route.startsWith("/v1/transactions/")) {
      const parts = route.slice("/v1/transactions/".length).split("/");
      const tid = decodeURIComponent(parts[0]);
      if (parts.length === 2 && parts[1] === "compensations" && method === "POST") {
        state.compensations.get(tid)?.push(body);
        return send(201, { tx_id: tid, compensation: body });
      }
      if (parts.length === 2 && parts[1] === "commit" && method === "POST") {
        const rec = state.transactions.get(tid);
        rec.status = "COMMITTED";
        return send(200, rec);
      }
      if (parts.length === 2 && parts[1] === "abort" && method === "POST") {
        const rec = state.transactions.get(tid);
        rec.status = "ABORTED";
        return send(200, rec);
      }
    }
    if (route === "/v1/policy") {
      if (method === "GET") return send(200, state.policy);
      if (method === "PUT") {
        Object.assign(state.policy, body);
        return send(200, state.policy);
      }
    }
    if (route === "/v1/audit" && method === "GET") {
      return send(200, { entries: [{ seq: 1, action: "init" }] });
    }
    if (route === "/v1/audit/verify" && method === "GET") {
      return send(200, { valid: true, entry_count: 5 });
    }
    return send(404, { error: `Unhandled route: ${method} ${route}` });
  });

  return { server, state };
}

describe("URE TypeScript/Node.js SDK (REST v1 protocol)", () => {
  let tmpDir;
  let storageDir;
  let server;
  let state;
  let endpoint;
  const token = "tok_node_test_secret_12345";

  before(async () => {
    tmpDir = await mkdtemp(path.join(os.tmpdir(), "ure-node-sdk-"));
    storageDir = path.join(tmpDir, ".ure");
    await import("node:fs/promises").then((fs) => fs.mkdir(storageDir, { recursive: true }));
    await writeFile(path.join(storageDir, "api.token"), `${token}\n`, "utf-8");

    const mock = createMockServer(token);
    server = mock.server;
    state = mock.state;
    await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
    const addr = server.address();
    endpoint = `http://127.0.0.1:${addr.port}`;
  });

  after(async () => {
    await new Promise((resolve) => server.close(resolve));
    await rm(tmpDir, { recursive: true, force: true });
  });

  it("executes full REST v1 lifecycle using api.token file", async () => {
    const prev = process.env.URE_API_TOKEN;
    delete process.env.URE_API_TOKEN;
    const engine = new RecoveryEngine({ storage: storageDir, endpoint });
    try {
      assert.equal(engine.mode, "http");
      const health = await engine.healthCheck();
      assert.equal(health.ok, true);
      assert.equal(state.requests[0].auth, null);

      const init = await engine.initialize();
      assert.equal(init.version, "0.1.0");
      assert.equal(state.requests[1].auth, `Bearer ${token}`);

      const res = await engine.registerResource({
        id: "api-cfg",
        kind: "directory",
        path: "./config",
        exclude: ["*.tmp"],
      });
      assert.equal(res.id, "api-cfg");
      assert.equal((await engine.listResources()).length, 1);

      const chk = await engine.checkpoint("v1-base", { tags: { env: "test" }, wormHours: 12 });
      assert.equal(chk.id, "chk-0001");
      assert.equal(chk.tags.env, "test");
      assert.equal((await engine.inspect(chk.id)).label, "v1-base");

      const diff = await engine.diff(chk.id, "working");
      assert.deepEqual(diff.modified, ["config.json"]);
      assert.equal(diff.entropyDelta, 0.08);

      const ver = await engine.verify(chk.id);
      assert.equal(ver.valid, true);
      assert.equal(ver.signatureValid, true);

      const plan = await engine.planRecovery(chk.id);
      assert.equal(plan.requiresApproval, true);

      const rec = await engine.recover(chk.id, {
        approve: true,
        healthChecks: [{ kind: "http", target: "http://127.0.0.1:9999/ok" }],
      });
      assert.equal(rec.status, "COMMITTED");

      const reh = await engine.rehearsal(chk.id, { keepSandbox: true });
      assert.equal(reh.passed, true);
      assert.equal(reh.sandboxPath, "/tmp/sbx-1");

      assert.equal((await engine.gc({ dryRun: true })).reclaimed_bytes, 1024);
      assert.equal((await engine.history({ limit: 5 })).length, 1);
      assert.equal((await engine.setPolicy({ retain_count: 25 })).retain_count, 25);
      assert.equal((await engine.getPolicy()).retain_count, 25);
      assert.equal((await engine.listAudit({ limit: 5 })).length, 1);
      assert.equal((await engine.verifyAudit()).valid, true);

      await engine.deleteCheckpoint(chk.id);
      assert.equal((await engine.listCheckpoints()).length, 0);
      await engine.unregisterResource("api-cfg");
      assert.equal((await engine.listResources()).length, 0);
    } finally {
      await engine.close();
      if (prev !== undefined) process.env.URE_API_TOKEN = prev;
    }
  });

  it("handles withTransaction commit, auto-abort, and AgentSandbox policy breaches", async () => {
    const engine = new RecoveryEngine({ storage: storageDir, endpoint, apiToken: token });
    try {
      let okTxId = "";
      await engine.withTransaction(
        "deploy-ok",
        async (tx) => {
          okTxId = tx.txId;
          await tx.addCompensation({
            name: "revert-hook",
            kind: "http",
            target: "http://127.0.0.1:9000/undo",
            payload: { step: 1 },
          });
        },
        { idempotencyKey: "idem-ts-1" },
      );
      assert.equal(state.transactions.get(okTxId).status, "COMMITTED");
      assert.equal(state.compensations.get(okTxId).length, 1);

      let failTxId = "";
      await assert.rejects(
        () =>
          engine.withTransaction("deploy-fail", async (tx) => {
            failTxId = tx.txId;
            throw new Error("boom");
          }),
        /boom/,
      );
      assert.equal(state.transactions.get(failTxId).status, "ABORTED");

      const sandbox = new AgentSandbox(engine, { denyGlobs: ["secrets/**"], maxDeleted: 0 });
      state.diffOverride = {
        base_id: "chk-tx-3",
        target_id: "working",
        added: [],
        modified: ["secrets/key.pem"],
        deleted: [],
        entropy_delta: 0.1,
      };
      await assert.rejects(
        () => sandbox.run("agent-bad", async () => "nope"),
        (err) => err instanceof UrePolicyError && err.code === "ERR_BLAST_RADIUS",
      );
      state.diffOverride = null;
      assert.equal((await engine.listTransactions()).length, 3);
    } finally {
      await engine.close();
    }
  });

  it("maps HTTP errors and CLI exit codes 1..7 to typed error classes", async () => {
    const cases = [
      [400, { error: { code: "ERR_INVALID_INPUT", message: "bad", exit_code: 2 } }, UreValidationError],
      [404, { error: { code: "ERR_NOT_FOUND", message: "miss", exit_code: 3 } }, UreNotFoundError],
      [422, { error: { code: "ERR_INTEGRITY", message: "corrupt", exit_code: 4 } }, UreIntegrityError],
      [403, { error: { code: "ERR_WORM_LOCKED", message: "locked", exit_code: 5 } }, UrePolicyError],
      [502, { error: { code: "ERR_HEALTH_CHECK_FAILED", message: "down", exit_code: 6 } }, UreHealthCheckError],
      [409, { error: { code: "ERR_LOCKED", message: "busy", exit_code: 7 } }, UreLockError],
    ];
    const engine = new RecoveryEngine({ storage: storageDir, endpoint, apiToken: token });
    try {
      for (const [status, payload, ErrClass] of cases) {
        state.forcedError = { status, payload };
        await assert.rejects(() => engine.status(), (err) => err instanceof ErrClass);
      }
    } finally {
      await engine.close();
    }

    const exitMap = [
      [1, UreError],
      [2, UreValidationError],
      [3, UreNotFoundError],
      [4, UreIntegrityError],
      [5, UrePolicyError],
      [6, UreHealthCheckError],
      [7, UreLockError],
    ];
    for (const [code, ErrClass] of exitMap) {
      const err = errorForExitCode(code, `code ${code}`);
      assert.ok(err instanceof ErrClass);
      assert.equal(err.exitCode, code);
    }

    // Verify CliTransport surfaces missing/invalid binary errors without using a shell
    const missingTransport = new CliTransport({
      storage: storageDir,
      binaryPath: path.join(tmpDir, "nonexistent-ure-binary"),
    });
    await assert.rejects(() => missingTransport.requestCli(["status"]), (err) => err instanceof UreValidationError);

    // Verify HttpTransport handles unauthorized Bearer tokens as UrePolicyError
    const badAuthEngine = new RecoveryEngine({
      storage: storageDir,
      endpoint,
      apiToken: "invalid-token",
    });
    try {
      await assert.rejects(() => badAuthEngine.status(), (err) => err instanceof UrePolicyError);
    } finally {
      await badAuthEngine.close();
    }
  });
});

const liveBinary = findUreBinary();

describe(
  "URE TypeScript/Node.js SDK (live binary E2E)",
  { skip: liveBinary ? false : "Compiled ure binary not present" },
  () => {
    it("runs real CLI-IPC checkpoint/diff/verify/rehearsal/rollback flow", async () => {
      const tmp = await mkdtemp(path.join(os.tmpdir(), "ure-node-e2e-"));
      const storage = path.join(tmp, ".ure");
      const dataDir = path.join(tmp, "data");
      await import("node:fs/promises").then((fs) => fs.mkdir(dataDir, { recursive: true }));
      const cfg = path.join(dataDir, "service.json");
      const initial = '{"schema":1,"status":"ok"}\n';
      await writeFile(cfg, initial, "utf-8");

      const engine = new RecoveryEngine({ storage, binaryPath: liveBinary });
      try {
        await engine.initialize({ retainCount: 10 });
        await engine.registerResource({ id: "svc-data", kind: "directory", path: dataDir });
        const base = await engine.checkpoint("baseline", { tags: { suite: "node-e2e" } });
        assert.ok(base.id);

        await writeFile(cfg, '{"schema":2,"status":"broken"}\n', "utf-8");
        const diff = await engine.diff(base.id, "working");
        assert.ok(diff.modified.length + diff.added.length + diff.deleted.length > 0);

        const ver = await engine.verify(base.id);
        assert.equal(ver.valid, true);

        const reh = await engine.rehearsal(base.id);
        assert.equal(reh.passed, true);

        const preTx = await readFile(cfg, "utf-8");
        await assert.rejects(
          () =>
            engine.withTransaction("bad-migration", async () => {
              await writeFile(cfg, "CORRUPTED", "utf-8");
              throw new Error("migration failed");
            }),
          /migration failed/,
        );
        assert.equal(await readFile(cfg, "utf-8"), preTx);

        await engine.recover(base.id, { approve: true });
        assert.equal(await readFile(cfg, "utf-8"), initial);
        assert.equal((await engine.verifyAudit()).valid, true);
      } finally {
        await engine.close();
        await rm(tmp, { recursive: true, force: true });
      }
    });
  },
);
