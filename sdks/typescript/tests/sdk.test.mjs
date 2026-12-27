import assert from "node:assert/strict";
import { existsSync } from "node:fs";
import { mkdtemp, readFile, realpath, rm, writeFile } from "node:fs/promises";
import http from "node:http";
import net from "node:net";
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
  resolveBinaryPath,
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
    if (route === "/v1/checkpoints/prune" && method === "POST") {
      return send(200, { dry_run: body.dry_run, kept: 1, pruned: [], protected: {} });
    }
    if (route === "/v1/doctor" && method === "POST") {
      return send(200, { healthy: false, healed: body.heal, findings: [] });
    }
    if (route.startsWith("/v1/checkpoints/")) {
      const parts = route.slice("/v1/checkpoints/".length).split("/");
      const id = decodeURIComponent(parts[0]);
      if (parts.length === 1) {
        if (method === "GET") {
          const rec = state.checkpoints.get(id);
          return rec ? send(200, { record: rec, manifest: { files: [] } }) : send(404, { error: "missing", exit_code: 3 });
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
        policy_allowed: false,
        policy_reason: "approval required",
        diff: {
          added: [{ rel_path: "new.txt" }],
          modified: [{ rel_path: "config.json" }],
          deleted: [],
          entropy_delta: 0.5,
          immutable_violations: ["config.json"],
        },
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
        const key = body.idempotency_key;
        const old = [...state.transactions.values()].find((t) => key && t.idempotency_key === key);
        if (old) return send(201, old);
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
      assert.equal(plan.policyAllowed, false);
      assert.deepEqual(plan.actions, [
        { action: "delete", path: "new.txt" },
        { action: "restore", path: "config.json" },
      ]);
      assert.deepEqual(plan.conflicts, ["config.json"]);
      assert.equal(plan.entropyDelta, 0.5);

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

  it("refuses a finished transaction and an unconfirmed delete", async () => {
    const engine = new RecoveryEngine({ storage: storageDir, endpoint, apiToken: token });
    const options = { idempotencyKey: "again" };
    await assert.rejects(engine.withTransaction("t", async () => { throw new Error("boom"); }, options), /boom/);
    let ran = false;
    await assert.rejects(engine.withTransaction("t", async () => { ran = true; }, options), UreValidationError);
    assert.equal(ran, false);

    const before = state.requests.length;
    await assert.rejects(engine.deleteCheckpoint("chk-1", { yes: false }), UreValidationError);
    await assert.rejects(engine.setPolicy({ immutable_globs: "*.pem" }), UreValidationError);
    assert.equal(state.requests.length, before);
    assert.equal((await engine.prune({ dryRun: true })).dry_run, true);
    assert.equal((await engine.doctor({ heal: true })).healed, true);
    await engine.checkpoint("part", { resourceIds: ["a"] });
    assert.deepEqual(state.requests.at(-1).body.resource_ids, ["a"]);
  });

  it("applies the engine's rules in AgentSandbox", async () => {
    const engine = new RecoveryEngine({ storage: storageDir, endpoint, apiToken: token });
    const blocked = async (diff, options) => {
      state.diffOverride = { modified: [], entropy_delta: 0.1, ...diff };
      try {
        await new AgentSandbox(engine, options).run("g", async () => undefined);
        return false;
      } catch (err) {
        assert.ok(err instanceof UrePolicyError, String(err));
        return true;
      } finally {
        state.diffOverride = null;
      }
    };
    for (const [file, glob, expected] of [
      ["sub/x.env", "x.env", true],
      ["sub/.env", ".env*", true],
      ["a.txt", "**/a.txt", true],
      ["x/y/a.txt", "**/a.txt", true],
      ["secrets/a/b", "secrets/**", true],
      ["secrets/a/b", "secrets/*", false],
      ["src/node_modules/p/i.js", "**/node_modules/**", true],
      ["k1.pem", "k[0-9].pem", true],
      ["kx.pem", "k[^0-9].pem", true],
      ["k1.pem", "k[^0-9].pem", false],
      ["a+b.txt", "a+?.txt", true],
      ["notes.txt", "", false],
    ]) {
      const got = await blocked({ modified: [{ rel_path: file }] }, { denyGlobs: [glob] });
      assert.equal(got, expected, `${file} ${glob}`);
    }
    assert.equal(await blocked({ max_file_entropy_delta: 7.7 }, { maxEntropyDelta: 1 }), true);
    assert.equal(await blocked({ immutable_violations: ["a"] }, {}), true);
  });

  it("keeps the report of a failed HTTP operation", async () => {
    const engine = new RecoveryEngine({ storage: storageDir, endpoint, apiToken: token });
    state.forcedError = {
      status: 502,
      payload: {
        report: { op_id: "rec-1", rolled_back: true },
        error: { code: "ERR_HEALTH_CHECK_FAILED", message: "down", exit_code: 6 },
      },
    };
    await assert.rejects(engine.recover("chk-1"), (err) => err.details.report.rolled_back === true);
    state.forcedError = { status: 422, payload: { valid: false, broken_seq: 3, failure_desc: "hash mismatch" } };
    await assert.rejects(
      engine.verifyAudit(),
      (err) => err instanceof UreIntegrityError && err.message === "hash mismatch" && err.details.broken_seq === 3,
    );
  });

  it("reports lost connections and timeouts as UreError", async () => {
    let calls = 0;
    const srv = net.createServer((socket) => {
      socket.on("error", () => {}).resume();
      calls += 1;
      // First a response that breaks off in the middle, then none at all.
      if (calls === 1) socket.once("data", () => socket.end("HTTP/1.1 200 OK\r\nContent-Length: 99\r\n\r\n{"));
    });
    await new Promise((resolve) => srv.listen(0, "127.0.0.1", resolve));
    const engine = new RecoveryEngine({
      storage: storageDir,
      endpoint: `http://127.0.0.1:${srv.address().port}`,
      apiToken: token,
      timeoutMs: 300,
    });
    try {
      await assert.rejects(engine.status(), (err) => err instanceof UreError && /failed/.test(err.message));
      await assert.rejects(engine.status(), (err) => err instanceof UreError && /timed out/.test(err.message));
    } finally {
      await new Promise((resolve) => srv.close(resolve));
    }
  });

  it("builds CLI arguments and accepts an unhealthy doctor report", async () => {
    const calls = [];
    let answer = async () => ({});
    const engine = new RecoveryEngine({}, {
      mode: "cli",
      requestCli: (args) => (calls.push(args), answer()),
      close: async () => {},
    });
    await engine.setPolicy({ require_approval: true, retain_count: 5, immutable_globs: [], updated_at: "x" });
    await engine.setPolicy({ immutable_globs: ["*.pem"], retain_count: null });
    await engine.prune({ dryRun: true });
    await engine.prune();
    await engine.checkpoint("part", { resourceIds: ["a", "b"] });
    await assert.rejects(engine.setPolicy({ require_aproval: true }), UreValidationError);
    assert.deepEqual(calls, [
      ["policy", "set", "--require-approval=true", "--retain-count=5", "--clear-immutable-globs"],
      ["policy", "set", "--immutable-glob", "*.pem"],
      ["checkpoint", "prune", "--dry-run"],
      ["checkpoint", "prune", "--yes"],
      ["checkpoint", "create", "--label", "part", "--resource", "a", "--resource", "b"],
    ]);

    const fail = (details) => async () => { throw errorForExitCode(1, "x", { details }); };
    answer = fail({ healthy: false, healed: true, findings: [] });
    assert.equal((await engine.doctor({ heal: true })).healthy, false);
    answer = fail({ error: { code: "ERR_IO" } });
    await assert.rejects(engine.doctor(), UreError);
  });

  it("finds a binary in the current directory and without .exe", async () => {
    const win = process.platform === "win32";
    const file = path.join(await realpath(tmpDir), win ? "ure-test.exe" : "ure-test");
    await writeFile(file, "");
    const before = process.cwd();
    process.chdir(path.dirname(file));
    try {
      assert.equal(await resolveBinaryPath("ure-test"), file);
      assert.equal(await resolveBinaryPath(`./${path.basename(file)}`), file);
      // A directory is not a binary.
      await assert.rejects(resolveBinaryPath(storageDir), UreValidationError);
    } finally {
      process.chdir(before);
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
