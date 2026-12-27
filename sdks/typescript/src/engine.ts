import { UreError, UrePolicyError } from "./errors.ts";
import {
  type AgentGuardOptions,
  type AuditVerification,
  type Checkpoint,
  type CheckpointOptions,
  type CompensationOptions,
  type DiffReport,
  type HealthCheck,
  type InitOptions,
  type RecoverOptions,
  type RecoveryEngineOptions,
  type RecoveryPlan,
  type RecoveryResult,
  type RegisterResourceOptions,
  type RehearsalOptions,
  type RehearsalReport,
  type Resource,
  type TransactionOptions,
  type TransactionRecord,
  type VerificationReport,
  normalizeAuditVerification,
  normalizeCheckpoint,
  normalizeDiff,
  normalizeRecoveryPlan,
  normalizeRecoveryResult,
  normalizeRehearsal,
  normalizeResource,
  normalizeTransaction,
  normalizeVerification,
} from "./models.ts";
import { CliTransport, HttpTransport, type Transport } from "./transport.ts";

function extractList(payload: unknown, ...keys: string[]): unknown[] {
  if (Array.isArray(payload)) return payload;
  if (payload && typeof payload === "object") {
    const rec = payload as Record<string, unknown>;
    for (const key of keys) {
      const value = rec[key];
      if (Array.isArray(value)) return value;
    }
  }
  return [];
}

function asObject(payload: unknown): Record<string, unknown> {
  if (payload && typeof payload === "object" && !Array.isArray(payload)) {
    return payload as Record<string, unknown>;
  }
  return { result: payload };
}

function globToRegExp(glob: string): RegExp {
  let re = "^";
  let i = 0;
  while (i < glob.length) {
    const ch = glob[i] ?? "";
    if (ch === "*") {
      if (glob[i + 1] === "*") {
        re += ".*";
        i += 2;
      } else {
        re += "[^/]*";
        i += 1;
      }
    } else if (ch === "?") {
      re += "[^/]";
      i += 1;
    } else if (/[.+^${}()|[\]\\]/.test(ch)) {
      re += `\\${ch}`;
      i += 1;
    } else {
      re += ch;
      i += 1;
    }
  }
  return new RegExp(`${re}$`);
}

function checkBlastRadius(diff: DiffReport, options: AgentGuardOptions): string[] {
  const violations: string[] = [];
  const denyGlobs = options.denyGlobs ?? [];
  const denyMatchers = denyGlobs.map((g) => ({ glob: g, regex: globToRegExp(g) }));
  const touched = [...diff.added, ...diff.modified, ...diff.deleted];

  for (const file of touched) {
    const norm = file.replaceAll("\\", "/");
    for (const matcher of denyMatchers) {
      if (matcher.regex.test(norm)) {
        violations.push(`Protected path touched (${matcher.glob}): ${norm}`);
      }
    }
  }
  if (options.maxDeleted !== undefined && diff.deleted.length > options.maxDeleted) {
    violations.push(
      `Deleted file count ${diff.deleted.length} exceeds maxDeleted=${options.maxDeleted}`,
    );
  }
  if (
    options.maxEntropyDelta !== undefined &&
    diff.entropyDelta > options.maxEntropyDelta
  ) {
    violations.push(
      `Entropy delta ${diff.entropyDelta.toFixed(4)} exceeds maxEntropyDelta=${options.maxEntropyDelta}`,
    );
  }
  return violations;
}

function healthCliFlags(checks: HealthCheck[] | undefined, allowTcp: boolean): string[] {
  if (!checks) return [];
  const flags: string[] = [];
  for (const c of checks) {
    if (!c.target) continue;
    if (c.kind === "http") flags.push("--health-http", c.target);
    else if (c.kind === "tcp" && allowTcp) flags.push("--health-tcp", c.target);
    else if (c.kind === "sqlite") flags.push("--health-sqlite", c.target);
  }
  return flags;
}

export class TransactionScope {
  private readonly engine: RecoveryEngine;
  record: TransactionRecord;
  readonly id: string;
  readonly txId: string;
  readonly label: string;
  readonly checkpointId: string;
  status: string;
  closed = false;
  abortError: unknown;

  constructor(engine: RecoveryEngine, record: TransactionRecord) {
    this.engine = engine;
    this.record = record;
    this.id = record.id;
    this.txId = record.id;
    this.label = record.label;
    this.checkpointId = record.checkpointId;
    this.status = record.status;
  }

  async addCompensation(options: CompensationOptions): Promise<Record<string, unknown>> {
    return this.engine._addCompensation(this.txId, options);
  }

  async commit(): Promise<TransactionRecord> {
    const rec = await this.engine._commitTransaction(this.txId);
    this.record = rec;
    this.status = rec.status || "COMMITTED";
    this.closed = true;
    return rec;
  }

  async abort(options: { approve?: boolean } = {}): Promise<TransactionRecord> {
    const rec = await this.engine._abortTransaction(this.txId, options.approve ?? false);
    this.record = rec;
    this.status = rec.status || "ABORTED";
    this.closed = true;
    return rec;
  }
}

export class RecoveryEngine {
  readonly storage: string;
  readonly endpoint: string | undefined;
  readonly retention: number | undefined;
  private readonly transport: Transport;

  constructor(options: RecoveryEngineOptions = {}, transport?: Transport) {
    this.storage = options.storage ?? "./.ure";
    this.endpoint = options.endpoint;
    this.retention = options.retention;

    if (transport) {
      this.transport = transport;
    } else if (options.endpoint) {
      this.transport = new HttpTransport({
        endpoint: options.endpoint,
        storage: this.storage,
        apiToken: options.apiToken,
        timeoutMs: options.timeoutMs,
      });
    } else {
      this.transport = new CliTransport({
        storage: this.storage,
        binaryPath: options.binaryPath,
        timeoutMs: options.timeoutMs,
      });
    }
  }

  get mode(): "cli" | "http" {
    return this.transport.mode;
  }

  async [Symbol.asyncDispose](): Promise<void> {
    await this.close();
  }

  async close(): Promise<void> {
    await this.transport.close();
  }

  async initialize(options: InitOptions = {}): Promise<Record<string, unknown>> {
    if (this.mode === "http") {
      return this.status();
    }
    const args = ["init"];
    if (options.hash) args.push("--hash", options.hash);
    if (options.cipher) args.push("--cipher", options.cipher);
    if (options.compression) args.push("--compression", options.compression);
    const retainCount = options.retainCount ?? this.retention;
    if (retainCount !== undefined) args.push("--retain-count", String(retainCount));
    return asObject(await this.transport.requestCli(args));
  }

  async status(): Promise<Record<string, unknown>> {
    const res =
      this.mode === "http"
        ? await this.transport.requestHttp("GET", "/v1/status")
        : await this.transport.requestCli(["status"]);
    return asObject(res);
  }

  async healthCheck(): Promise<Record<string, unknown>> {
    if (this.mode === "http") {
      return asObject(await this.transport.requestHttp("GET", "/v1/healthz", { auth: false }));
    }
    const st = await this.status();
    return "ok" in st ? st : { ok: true, ...st };
  }

  async history(options: { limit?: number } = {}): Promise<Array<Record<string, unknown>>> {
    const res =
      this.mode === "http"
        ? await this.transport.requestHttp("GET", "/v1/history", {
            query: { limit: options.limit },
          })
        : await this.transport.requestCli(
            options.limit !== undefined ? ["history", "--limit", String(options.limit)] : ["history"],
          );
    return extractList(res, "history", "items", "events").map((item) => asObject(item));
  }

  async registerResource(options: RegisterResourceOptions): Promise<Resource> {
    const excludes = options.exclude ?? [];
    if (this.mode === "http") {
      const body: Record<string, unknown> = {
        id: options.id,
        kind: options.kind,
        path: options.path,
        exclude: excludes,
      };
      if (options.dsn !== undefined) body["dsn"] = options.dsn;
      return normalizeResource(await this.transport.requestHttp("POST", "/v1/resources", { body }));
    }
    const args = ["resource", "add", "--id", options.id, "--kind", options.kind, "--path", options.path];
    for (const pattern of excludes) args.push("--exclude", pattern);
    if (options.dsn !== undefined) args.push("--dsn", options.dsn);
    return normalizeResource(await this.transport.requestCli(args));
  }

  async unregisterResource(resourceId: string): Promise<Record<string, unknown>> {
    const res =
      this.mode === "http"
        ? await this.transport.requestHttp(
            "DELETE",
            `/v1/resources/${encodeURIComponent(resourceId)}`,
          )
        : await this.transport.requestCli(["resource", "remove", resourceId]);
    return asObject(res);
  }

  async listResources(): Promise<Resource[]> {
    const res =
      this.mode === "http"
        ? await this.transport.requestHttp("GET", "/v1/resources")
        : await this.transport.requestCli(["resource", "list"]);
    return extractList(res, "resources", "items").map((item) => normalizeResource(item));
  }

  async checkpoint(label = "", options: CheckpointOptions = {}): Promise<Checkpoint> {
    const effectiveLabel = options.label ?? label;
    const tags = options.tags ?? {};
    if (this.mode === "http") {
      const body: Record<string, unknown> = { label: effectiveLabel, tags };
      if (options.parentId) body["parent_id"] = options.parentId;
      if (options.signKey) body["sign_key"] = options.signKey;
      if (options.wormHours !== undefined) body["worm_hours"] = options.wormHours;
      return normalizeCheckpoint(
        await this.transport.requestHttp("POST", "/v1/checkpoints", { body }),
      );
    }
    const args = ["checkpoint", "create"];
    if (effectiveLabel) args.push("--label", effectiveLabel);
    for (const [k, v] of Object.entries(tags)) args.push("--tag", `${k}=${v}`);
    if (options.parentId) args.push("--parent", options.parentId);
    if (options.signKey) args.push("--sign-key", options.signKey);
    if (options.wormHours !== undefined) args.push("--worm-hours", String(options.wormHours));
    return normalizeCheckpoint(await this.transport.requestCli(args));
  }

  async listCheckpoints(): Promise<Checkpoint[]> {
    const res =
      this.mode === "http"
        ? await this.transport.requestHttp("GET", "/v1/checkpoints")
        : await this.transport.requestCli(["checkpoint", "list"]);
    return extractList(res, "checkpoints", "items").map((item) => normalizeCheckpoint(item));
  }

  async inspect(checkpointId: string): Promise<Checkpoint> {
    const res =
      this.mode === "http"
        ? await this.transport.requestHttp(
            "GET",
            `/v1/checkpoints/${encodeURIComponent(checkpointId)}`,
          )
        : await this.transport.requestCli(["checkpoint", "inspect", checkpointId]);
    return normalizeCheckpoint(res);
  }

  async diff(baseId: string, targetId = "working"): Promise<DiffReport> {
    const res =
      this.mode === "http"
        ? await this.transport.requestHttp(
            "GET",
            `/v1/checkpoints/${encodeURIComponent(baseId)}/diff/${encodeURIComponent(targetId)}`,
          )
        : await this.transport.requestCli(["checkpoint", "diff", baseId, targetId]);
    return normalizeDiff(res);
  }

  async verify(
    checkpointId: string,
    options: { pubKey?: string } = {},
  ): Promise<VerificationReport> {
    if (this.mode === "http") {
      const body: Record<string, unknown> = {};
      if (options.pubKey) body["pub_key"] = options.pubKey;
      return normalizeVerification(
        await this.transport.requestHttp(
          "POST",
          `/v1/checkpoints/${encodeURIComponent(checkpointId)}/verify`,
          { body },
        ),
      );
    }
    const args = ["checkpoint", "verify", checkpointId];
    if (options.pubKey) args.push("--pub-key", options.pubKey);
    return normalizeVerification(await this.transport.requestCli(args));
  }

  async deleteCheckpoint(
    checkpointId: string,
    options: { yes?: boolean } = {},
  ): Promise<Record<string, unknown>> {
    if (this.mode === "http") {
      return asObject(
        await this.transport.requestHttp(
          "DELETE",
          `/v1/checkpoints/${encodeURIComponent(checkpointId)}`,
        ),
      );
    }
    const args = ["checkpoint", "delete", checkpointId];
    if (options.yes !== false) args.push("--yes");
    return asObject(await this.transport.requestCli(args));
  }

  async gc(options: { dryRun?: boolean } = {}): Promise<Record<string, unknown>> {
    const dryRun = options.dryRun ?? false;
    const res =
      this.mode === "http"
        ? await this.transport.requestHttp("POST", "/v1/gc", { body: { dry_run: dryRun } })
        : await this.transport.requestCli(dryRun ? ["gc", "--dry-run"] : ["gc"]);
    return asObject(res);
  }

  async planRecovery(checkpointId: string): Promise<RecoveryPlan> {
    const res =
      this.mode === "http"
        ? await this.transport.requestHttp("POST", "/v1/recovery/plan", {
            body: { checkpoint_id: checkpointId },
          })
        : await this.transport.requestCli(["recovery", "plan", checkpointId]);
    return normalizeRecoveryPlan(res);
  }

  async recover(checkpointId: string, options: RecoverOptions = {}): Promise<RecoveryResult> {
    const approve = options.approve ?? false;
    const skipSafety = options.skipSafety ?? false;
    if (this.mode === "http") {
      const body: Record<string, unknown> = {
        checkpoint_id: checkpointId,
        approve,
        skip_safety: skipSafety,
      };
      if (options.healthChecks?.length) {
        body["health_checks"] = options.healthChecks.map((hc) => ({
          kind: hc.kind,
          target: hc.target,
          ...(hc.expectedStatus !== undefined ? { expected_status: hc.expectedStatus } : {}),
          ...(hc.timeoutSeconds !== undefined ? { timeout_seconds: hc.timeoutSeconds } : {}),
        }));
      }
      return normalizeRecoveryResult(
        await this.transport.requestHttp("POST", "/v1/recovery/execute", { body }),
      );
    }
    const args = ["recovery", "execute", checkpointId];
    if (approve) args.push("--approve");
    if (skipSafety) args.push("--skip-safety");
    args.push(...healthCliFlags(options.healthChecks, true));
    return normalizeRecoveryResult(await this.transport.requestCli(args));
  }

  async rehearsal(
    checkpointId: string,
    options: RehearsalOptions = {},
  ): Promise<RehearsalReport> {
    const keepSandbox = options.keepSandbox ?? false;
    if (this.mode === "http") {
      const body: Record<string, unknown> = {
        checkpoint_id: checkpointId,
        keep_sandbox: keepSandbox,
      };
      if (options.healthChecks?.length) {
        body["health_checks"] = options.healthChecks.map((hc) => ({
          kind: hc.kind,
          target: hc.target,
          ...(hc.expectedStatus !== undefined ? { expected_status: hc.expectedStatus } : {}),
          ...(hc.timeoutSeconds !== undefined ? { timeout_seconds: hc.timeoutSeconds } : {}),
        }));
      }
      return normalizeRehearsal(
        await this.transport.requestHttp("POST", "/v1/recovery/rehearsal", { body }),
      );
    }
    const args = ["recovery", "rehearsal", checkpointId];
    if (keepSandbox) args.push("--keep-sandbox");
    args.push(...healthCliFlags(options.healthChecks, false));
    return normalizeRehearsal(await this.transport.requestCli(args));
  }

  async beginTransaction(
    label: string,
    options: { idempotencyKey?: string } = {},
  ): Promise<TransactionScope> {
    if (this.mode === "http") {
      const body: Record<string, unknown> = { label };
      if (options.idempotencyKey) body["idempotency_key"] = options.idempotencyKey;
      const rec = normalizeTransaction(
        await this.transport.requestHttp("POST", "/v1/transactions", { body }),
      );
      return new TransactionScope(this, rec);
    }
    const args = ["tx", "begin", "--label", label];
    if (options.idempotencyKey) args.push("--idempotency-key", options.idempotencyKey);
    const rec = normalizeTransaction(await this.transport.requestCli(args));
    return new TransactionScope(this, rec);
  }

  async listTransactions(): Promise<TransactionRecord[]> {
    const res =
      this.mode === "http"
        ? await this.transport.requestHttp("GET", "/v1/transactions")
        : await this.transport.requestCli(["tx", "list"]);
    return extractList(res, "transactions", "items").map((item) => normalizeTransaction(item));
  }

  async _addCompensation(
    txId: string,
    options: CompensationOptions,
  ): Promise<Record<string, unknown>> {
    const method = options.method ?? "POST";
    if (this.mode === "http") {
      const body: Record<string, unknown> = {
        name: options.name,
        kind: options.kind,
        target: options.target,
        method,
      };
      if (options.payload !== undefined) body["payload"] = options.payload;
      return asObject(
        await this.transport.requestHttp(
          "POST",
          `/v1/transactions/${encodeURIComponent(txId)}/compensations`,
          { body },
        ),
      );
    }
    const args = [
      "tx",
      "compensate",
      txId,
      "--name",
      options.name,
      "--kind",
      options.kind,
      "--target",
      options.target,
      "--method",
      method,
    ];
    if (options.payload !== undefined) {
      const payloadStr =
        typeof options.payload === "string" ? options.payload : JSON.stringify(options.payload);
      args.push("--payload", payloadStr);
    }
    return asObject(await this.transport.requestCli(args));
  }

  async _commitTransaction(txId: string): Promise<TransactionRecord> {
    const res =
      this.mode === "http"
        ? await this.transport.requestHttp(
            "POST",
            `/v1/transactions/${encodeURIComponent(txId)}/commit`,
            { body: {} },
          )
        : await this.transport.requestCli(["tx", "commit", txId]);
    return normalizeTransaction(res);
  }

  async _abortTransaction(txId: string, approve: boolean): Promise<TransactionRecord> {
    const res =
      this.mode === "http"
        ? await this.transport.requestHttp(
            "POST",
            `/v1/transactions/${encodeURIComponent(txId)}/abort`,
            { body: { approve } },
          )
        : await this.transport.requestCli(
            approve ? ["tx", "abort", txId, "--approve"] : ["tx", "abort", txId],
          );
    return normalizeTransaction(res);
  }

  async withTransaction<T>(
    label: string,
    fn: (tx: TransactionScope) => Promise<T>,
    options: TransactionOptions = {},
  ): Promise<T> {
    const tx = await this.beginTransaction(label, {
      idempotencyKey: options.idempotencyKey,
    });
    const approveOnAbort = options.approveOnAbort ?? true;
    try {
      const result = await fn(tx);
      if (!tx.closed) {
        await tx.commit();
      }
      return result;
    } catch (err: unknown) {
      if (!tx.closed) {
        try {
          await tx.abort({ approve: approveOnAbort });
        } catch (abortErr: unknown) {
          tx.abortError = abortErr;
        }
      }
      throw err;
    }
  }

  async getPolicy(): Promise<Record<string, unknown>> {
    const res =
      this.mode === "http"
        ? await this.transport.requestHttp("GET", "/v1/policy")
        : await this.transport.requestCli(["policy", "show"]);
    return asObject(res);
  }

  async setPolicy(updates: Record<string, unknown>): Promise<Record<string, unknown>> {
    if (this.mode === "http") {
      return asObject(await this.transport.requestHttp("PUT", "/v1/policy", { body: updates }));
    }
    const args = ["policy", "set"];
    const flagMap: Record<string, string> = {
      require_approval: "--require-approval",
      require_signed: "--require-signed",
      max_recoveries_per_hour: "--max-recoveries-per-hour",
      retain_count: "--retain-count",
      retain_max_age_hours: "--retain-max-age-hours",
      max_entropy_delta: "--max-entropy-delta",
    };
    for (const [key, value] of Object.entries(updates)) {
      if (key === "immutable_globs" && Array.isArray(value)) {
        for (const glob of value) args.push("--immutable-glob", String(glob));
      } else if (key in flagMap && value !== undefined && value !== null) {
        const flag = flagMap[key]!;
        if (typeof value === "boolean") args.push(`${flag}=${value ? "true" : "false"}`);
        else args.push(flag, String(value));
      }
    }
    return asObject(await this.transport.requestCli(args));
  }

  async verifyAudit(): Promise<AuditVerification> {
    const res =
      this.mode === "http"
        ? await this.transport.requestHttp("GET", "/v1/audit/verify")
        : await this.transport.requestCli(["audit", "verify"]);
    return normalizeAuditVerification(res);
  }

  async listAudit(options: { limit?: number } = {}): Promise<Array<Record<string, unknown>>> {
    const res =
      this.mode === "http"
        ? await this.transport.requestHttp("GET", "/v1/audit", {
            query: { limit: options.limit },
          })
        : await this.transport.requestCli(
            options.limit !== undefined
              ? ["audit", "list", "--limit", String(options.limit)]
              : ["audit", "list"],
          );
    return extractList(res, "entries", "events", "audit", "items").map((item) => asObject(item));
  }

  async agentGuard(
    command: string[],
    label: string,
    options: AgentGuardOptions = {},
  ): Promise<Record<string, unknown>> {
    const args = ["agent", "guard", "--label", label];
    for (const glob of options.denyGlobs ?? []) args.push("--deny-glob", glob);
    if (options.maxDeleted !== undefined) args.push("--max-deleted", String(options.maxDeleted));
    if (options.maxEntropyDelta !== undefined) {
      args.push("--max-entropy-delta", String(options.maxEntropyDelta));
    }
    args.push(`--auto-revert=${options.autoRevert === false ? "false" : "true"}`);
    args.push("--", ...command);
    return asObject(await this.transport.requestCli(args));
  }
}

export class AgentSandbox {
  private readonly engine: RecoveryEngine;
  private readonly defaults: AgentGuardOptions;

  constructor(engine: RecoveryEngine, defaults: AgentGuardOptions = {}) {
    this.engine = engine;
    this.defaults = defaults;
  }

  async run<T>(
    label: string,
    fn: (tx: TransactionScope) => Promise<T>,
    overrides: AgentGuardOptions = {},
  ): Promise<T> {
    const opts: AgentGuardOptions = {
      denyGlobs: overrides.denyGlobs ?? this.defaults.denyGlobs,
      maxDeleted: overrides.maxDeleted ?? this.defaults.maxDeleted,
      maxEntropyDelta: overrides.maxEntropyDelta ?? this.defaults.maxEntropyDelta,
      approveOnAbort: overrides.approveOnAbort ?? this.defaults.approveOnAbort ?? true,
    };

    return this.engine.withTransaction(
      label,
      async (tx) => {
        const result = await fn(tx);
        const hasChecks =
          Boolean(opts.denyGlobs?.length) ||
          opts.maxDeleted !== undefined ||
          opts.maxEntropyDelta !== undefined;
        if (hasChecks && tx.checkpointId) {
          const diff = await this.engine.diff(tx.checkpointId, "working");
          const violations = checkBlastRadius(diff, opts);
          if (violations.length > 0) {
            throw new UrePolicyError(
              `Agent blast-radius policy violation: ${violations.join("; ")}`,
              { code: "ERR_BLAST_RADIUS", details: { violations } },
            );
          }
        }
        return result;
      },
      { approveOnAbort: opts.approveOnAbort },
    );
  }

  async guardCommand(
    command: string[],
    label: string,
    overrides: AgentGuardOptions = {},
  ): Promise<Record<string, unknown>> {
    if (this.engine.mode !== "cli") {
      throw new UreError("guardCommand requires CLI transport mode.");
    }
    return this.engine.agentGuard(command, label, {
      ...this.defaults,
      ...overrides,
    });
  }
}
