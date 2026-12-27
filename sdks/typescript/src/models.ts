export type ResourceKind = "file" | "directory" | "sqlite" | "postgres" | "custom";
export type HealthCheckKind = "http" | "tcp" | "sqlite";
export type CompensationKind = "http" | "file_delete" | "sql";

export interface HealthCheck {
  kind: HealthCheckKind;
  target: string;
  expectedStatus?: number;
  timeoutSeconds?: number;
}

export interface Resource {
  id: string;
  kind: string;
  path: string;
  exclude: string[];
  dsn?: string;
  raw: Record<string, unknown>;
}

export interface Checkpoint {
  id: string;
  label: string;
  parentId?: string;
  merkleRoot: string;
  createdAt: string;
  tags: Record<string, string>;
  signed: boolean;
  wormUntil?: string;
  fileCount: number;
  totalBytes: number;
  raw: Record<string, unknown>;
}

export interface DiffReport {
  baseId: string;
  targetId: string;
  added: string[];
  modified: string[];
  deleted: string[];
  entropyDelta: number;
  raw: Record<string, unknown>;
}

export interface VerificationReport {
  valid: boolean;
  checkpointId: string;
  errors: string[];
  checkedChunks: number;
  signatureValid?: boolean;
  raw: Record<string, unknown>;
}

export interface RecoveryPlan {
  checkpointId: string;
  requiresApproval: boolean;
  actions: Array<Record<string, unknown>>;
  conflicts: string[];
  entropyDelta: number;
  raw: Record<string, unknown>;
}

export interface RecoveryResult {
  status: string;
  operationId: string;
  checkpointId: string;
  safetyCheckpointId?: string;
  rolledBack: boolean;
  raw: Record<string, unknown>;
}

export interface RehearsalReport {
  passed: boolean;
  checkpointId: string;
  rtoMs: number;
  sandboxPath?: string;
  errors: string[];
  raw: Record<string, unknown>;
}

export interface AuditVerification {
  valid: boolean;
  entryCount: number;
  brokenAt?: number;
  errors: string[];
  raw: Record<string, unknown>;
}

export interface TransactionRecord {
  id: string;
  label: string;
  checkpointId: string;
  status: string;
  idempotencyKey?: string;
  raw: Record<string, unknown>;
}

export interface RecoveryEngineOptions {
  storage?: string;
  endpoint?: string;
  apiToken?: string;
  binaryPath?: string;
  retention?: number;
  timeoutMs?: number;
}

export interface InitOptions {
  hash?: "sha256" | "blake2b-256";
  cipher?: "none" | "aes-256-gcm" | "xchacha20-poly1305";
  compression?: "zstd" | "none";
  retainCount?: number;
}

export interface RegisterResourceOptions {
  id: string;
  kind: ResourceKind;
  path: string;
  exclude?: string[];
  dsn?: string;
}

export interface CheckpointOptions {
  label?: string;
  tags?: Record<string, string>;
  parentId?: string;
  signKey?: string;
  wormHours?: number;
}

export interface RecoverOptions {
  approve?: boolean;
  skipSafety?: boolean;
  healthChecks?: HealthCheck[];
}

export interface RehearsalOptions {
  keepSandbox?: boolean;
  healthChecks?: HealthCheck[];
}

export interface CompensationOptions {
  name: string;
  kind: CompensationKind;
  target: string;
  method?: string;
  payload?: Record<string, unknown> | string;
}

export interface TransactionOptions {
  idempotencyKey?: string;
  approveOnAbort?: boolean;
}

export interface AgentGuardOptions {
  denyGlobs?: string[];
  maxDeleted?: number;
  maxEntropyDelta?: number;
  approveOnAbort?: boolean;
  autoRevert?: boolean;
}

function asRecord(input: unknown): Record<string, unknown> {
  if (input && typeof input === "object" && !Array.isArray(input)) {
    return input as Record<string, unknown>;
  }
  return { value: input };
}

function asStringArray(input: unknown): string[] {
  return Array.isArray(input) ? input.map((v) => String(v)) : [];
}

function asDiffPathArray(input: unknown): string[] {
  if (!Array.isArray(input)) return [];
  const out: string[] = [];
  for (const item of input) {
    if (item && typeof item === "object") {
      const rec = item as Record<string, unknown>;
      const p = rec["rel_path"] ?? rec["path"];
      if (p) out.push(String(p));
    } else if (item !== undefined && item !== null) {
      out.push(String(item));
    }
  }
  return out;
}

export function normalizeResource(input: unknown): Resource {
  const d = asRecord(input);
  return {
    id: String(d["id"] ?? d["resource_id"] ?? ""),
    kind: String(d["kind"] ?? ""),
    path: String(d["path"] ?? ""),
    exclude: asStringArray(d["exclude"] ?? d["excludes"]),
    dsn: typeof d["dsn"] === "string" ? d["dsn"] : undefined,
    raw: d,
  };
}

export function normalizeCheckpoint(input: unknown): Checkpoint {
  const d = asRecord(input);
  const rawTags = d["tags"];
  const tags: Record<string, string> = {};
  if (rawTags && typeof rawTags === "object" && !Array.isArray(rawTags)) {
    for (const [k, v] of Object.entries(rawTags as Record<string, unknown>)) {
      tags[k] = String(v);
    }
  }
  return {
    id: String(d["id"] ?? d["checkpoint_id"] ?? ""),
    label: String(d["label"] ?? ""),
    parentId: typeof d["parent_id"] === "string" && d["parent_id"] ? d["parent_id"] : undefined,
    merkleRoot: String(d["merkle_root"] ?? d["root_hash"] ?? ""),
    createdAt: String(d["created_at"] ?? d["timestamp"] ?? ""),
    tags,
    signed: Boolean(d["signed"] || d["signature"]),
    wormUntil:
      typeof (d["worm_until"] ?? d["worm_retain_until"]) === "string" &&
      Boolean(d["worm_until"] ?? d["worm_retain_until"])
        ? String(d["worm_until"] ?? d["worm_retain_until"])
        : undefined,
    fileCount: Number(d["file_count"] ?? d["entries_count"] ?? 0),
    totalBytes: Number(d["total_bytes"] ?? d["logical_bytes"] ?? d["size_bytes"] ?? 0),
    raw: d,
  };
}

export function normalizeDiff(input: unknown): DiffReport {
  const d = asRecord(input);
  return {
    baseId: String(d["base_id"] ?? d["base"] ?? ""),
    targetId: String(d["target_id"] ?? d["target"] ?? ""),
    added: asDiffPathArray(d["added"]),
    modified: asDiffPathArray(d["modified"]),
    deleted: asDiffPathArray(d["deleted"]),
    entropyDelta: Number(d["entropy_delta"] ?? d["max_entropy_delta"] ?? 0),
    raw: d,
  };
}

export function normalizeVerification(input: unknown): VerificationReport {
  const d = asRecord(input);
  const valid = d["valid"] !== undefined ? Boolean(d["valid"]) : Boolean(d["ok"]);
  return {
    valid,
    checkpointId: String(d["checkpoint_id"] ?? d["id"] ?? ""),
    errors: asStringArray(d["errors"]),
    checkedChunks: Number(
      d["checked_chunks"] ?? d["chunks_verified"] ?? d["verified_chunks"] ?? 0,
    ),
    signatureValid: typeof d["signature_valid"] === "boolean" ? d["signature_valid"] : undefined,
    raw: d,
  };
}

export function normalizeRecoveryPlan(input: unknown): RecoveryPlan {
  const d = asRecord(input);
  const rawActions = d["actions"] ?? d["changes"];
  const actions = Array.isArray(rawActions)
    ? rawActions.map((a) => asRecord(a))
    : [];
  return {
    checkpointId: String(d["checkpoint_id"] ?? d["id"] ?? ""),
    requiresApproval: Boolean(d["requires_approval"] ?? d["approval_required"]),
    actions,
    conflicts: asStringArray(d["conflicts"]),
    entropyDelta: Number(d["entropy_delta"] ?? 0),
    raw: d,
  };
}

export function normalizeRecoveryResult(input: unknown): RecoveryResult {
  const d = asRecord(input);
  const safety = d["safety_checkpoint_id"] ?? d["pre_recovery_checkpoint_id"];
  return {
    status: String(d["status"] ?? d["state"] ?? ""),
    operationId: String(d["operation_id"] ?? d["op_id"] ?? ""),
    checkpointId: String(d["checkpoint_id"] ?? d["target_checkpoint_id"] ?? ""),
    safetyCheckpointId: typeof safety === "string" && safety ? safety : undefined,
    rolledBack: Boolean(d["rolled_back"]),
    raw: d,
  };
}

export function normalizeRehearsal(input: unknown): RehearsalReport {
  const d = asRecord(input);
  const passed =
    d["passed"] !== undefined
      ? Boolean(d["passed"])
      : d["success"] !== undefined
        ? Boolean(d["success"])
        : d["valid"] !== undefined
          ? Boolean(d["valid"])
          : Boolean(d["ok"]);
  return {
    passed,
    checkpointId: String(d["checkpoint_id"] ?? d["id"] ?? ""),
    rtoMs: Number(d["rto_ms"] ?? d["measured_rto_ms"] ?? d["duration_ms"] ?? 0),
    sandboxPath: typeof d["sandbox_path"] === "string" && d["sandbox_path"] ? d["sandbox_path"] : undefined,
    errors: asStringArray(d["errors"]),
    raw: d,
  };
}

export function normalizeAuditVerification(input: unknown): AuditVerification {
  const d = asRecord(input);
  const valid = d["valid"] !== undefined ? Boolean(d["valid"]) : Boolean(d["ok"]);
  return {
    valid,
    entryCount: Number(d["entry_count"] ?? d["entries"] ?? d["count"] ?? 0),
    brokenAt: typeof d["broken_at"] === "number" ? d["broken_at"] : undefined,
    errors: asStringArray(d["errors"]),
    raw: d,
  };
}

export function normalizeTransaction(input: unknown): TransactionRecord {
  const d = asRecord(input);
  return {
    id: String(d["id"] ?? d["tx_id"] ?? ""),
    label: String(d["label"] ?? ""),
    checkpointId: String(d["checkpoint_id"] ?? d["baseline_checkpoint_id"] ?? ""),
    status: String(d["status"] ?? d["state"] ?? ""),
    idempotencyKey:
      typeof d["idempotency_key"] === "string" && d["idempotency_key"]
        ? d["idempotency_key"]
        : undefined,
    raw: d,
  };
}
