export interface UreErrorOptions {
  code?: string;
  exitCode?: number;
  httpStatus?: number;
  details?: unknown;
  cause?: unknown;
}

export class UreError extends Error {
  readonly code: string;
  readonly exitCode: number;
  readonly httpStatus: number | undefined;
  readonly details: unknown;

  constructor(message: string, options: UreErrorOptions = {}) {
    super(message, options.cause !== undefined ? { cause: options.cause } : undefined);
    this.name = this.constructor.name;
    this.code = options.code ?? "ERR_INTERNAL";
    this.exitCode = options.exitCode ?? 1;
    this.httpStatus = options.httpStatus;
    this.details = options.details;
  }
}

export class UreValidationError extends UreError {
  constructor(message: string, options: UreErrorOptions = {}) {
    super(message, { ...options, code: options.code ?? "ERR_INVALID_INPUT", exitCode: options.exitCode ?? 2 });
  }
}

export class UreNotFoundError extends UreError {
  constructor(message: string, options: UreErrorOptions = {}) {
    super(message, { ...options, code: options.code ?? "ERR_NOT_FOUND", exitCode: options.exitCode ?? 3 });
  }
}

export class UreIntegrityError extends UreError {
  constructor(message: string, options: UreErrorOptions = {}) {
    super(message, { ...options, code: options.code ?? "ERR_INTEGRITY", exitCode: options.exitCode ?? 4 });
  }
}

export class UrePolicyError extends UreError {
  constructor(message: string, options: UreErrorOptions = {}) {
    super(message, { ...options, code: options.code ?? "ERR_POLICY", exitCode: options.exitCode ?? 5 });
  }
}

export class UreHealthCheckError extends UreError {
  constructor(message: string, options: UreErrorOptions = {}) {
    super(message, { ...options, code: options.code ?? "ERR_HEALTH_CHECK_FAILED", exitCode: options.exitCode ?? 6 });
  }
}

export class UreLockError extends UreError {
  constructor(message: string, options: UreErrorOptions = {}) {
    super(message, { ...options, code: options.code ?? "ERR_LOCKED", exitCode: options.exitCode ?? 7 });
  }
}

type UreErrorConstructor = new (message: string, options?: UreErrorOptions) => UreError;

const EXIT_CODE_MAP: Record<number, UreErrorConstructor> = {
  1: UreError,
  2: UreValidationError,
  3: UreNotFoundError,
  4: UreIntegrityError,
  5: UrePolicyError,
  6: UreHealthCheckError,
  7: UreLockError,
};

const CODE_PREFIX_RULES: ReadonlyArray<[ReadonlyArray<string>, UreErrorConstructor]> = [
  [["ERR_INVALID", "ERR_CONFIG", "ERR_VALIDATION"], UreValidationError],
  [["ERR_NOT_FOUND"], UreNotFoundError],
  [["ERR_INTEGRITY", "ERR_SIGNATURE", "ERR_CRYPTO", "ERR_DECRYPT"], UreIntegrityError],
  [["ERR_POLICY", "ERR_APPROVAL", "ERR_WORM", "ERR_BLAST"], UrePolicyError],
  [["ERR_HEALTH"], UreHealthCheckError],
  [["ERR_LOCK"], UreLockError],
];

const HTTP_STATUS_MAP: Record<number, UreErrorConstructor> = {
  400: UreValidationError,
  401: UrePolicyError,
  403: UrePolicyError,
  404: UreNotFoundError,
  409: UreLockError,
  422: UreIntegrityError,
  423: UreLockError,
  428: UrePolicyError,
  429: UrePolicyError,
  502: UreHealthCheckError,
};

function classForCode(code: string | undefined): UreErrorConstructor | undefined {
  if (!code) return undefined;
  const upper = code.toUpperCase();
  for (const [prefixes, ctor] of CODE_PREFIX_RULES) {
    if (prefixes.some((p) => upper.startsWith(p))) {
      return ctor;
    }
  }
  return undefined;
}

export function errorForExitCode(
  exitCode: number,
  message: string,
  options: Omit<UreErrorOptions, "exitCode"> = {},
): UreError {
  const Ctor = EXIT_CODE_MAP[exitCode] ?? classForCode(options.code) ?? UreError;
  return new Ctor(message, { ...options, exitCode });
}

export function errorForHttpResponse(
  status: number,
  payload: unknown,
  fallbackText = "",
): UreError {
  let message = fallbackText || `URE HTTP error ${status}`;
  let code: string | undefined;
  let exitCode: number | undefined;
  let details: unknown;

  if (payload && typeof payload === "object") {
    const rec = payload as Record<string, unknown>;
    const err = rec["error"];
    if (err && typeof err === "object") {
      const e = err as Record<string, unknown>;
      if (typeof e["message"] === "string" && e["message"]) message = e["message"];
      if (e["code"] !== undefined) code = String(e["code"]);
      if (typeof e["exit_code"] === "number") exitCode = e["exit_code"];
      details = e["details"] ?? rec;
    } else if (typeof err === "string") {
      message = err;
      if (rec["code"] !== undefined) code = String(rec["code"]);
      if (typeof rec["exit_code"] === "number") exitCode = rec["exit_code"];
      details = rec["details"];
    } else {
      message = String(rec["message"] || rec["failure_desc"] || message);
      if (rec["code"] !== undefined) code = String(rec["code"]);
      if (typeof rec["exit_code"] === "number") exitCode = rec["exit_code"];
      details = rec["details"] ?? rec;
    }
  }

  if (exitCode !== undefined && exitCode in EXIT_CODE_MAP) {
    return errorForExitCode(exitCode, message, { code, httpStatus: status, details });
  }

  const Ctor = classForCode(code) ?? HTTP_STATUS_MAP[status] ?? UreError;
  return new Ctor(message, { code, httpStatus: status, details });
}
