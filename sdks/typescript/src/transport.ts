import { execFile } from "node:child_process";
import { constants as fsConstants } from "node:fs";
import { access, readFile } from "node:fs/promises";
import path from "node:path";
import { promisify } from "node:util";
import {
  UreError,
  UreValidationError,
  errorForExitCode,
  errorForHttpResponse,
} from "./errors.ts";

const execFileAsync = promisify(execFile);

export interface HttpRequestOptions {
  body?: Record<string, unknown>;
  auth?: boolean;
  query?: Record<string, string | number | boolean | undefined>;
}

export interface Transport {
  readonly mode: "cli" | "http";
  requestCli(args: string[]): Promise<unknown>;
  requestHttp(method: string, route: string, options?: HttpRequestOptions): Promise<unknown>;
  close(): Promise<void>;
}

async function isReadableFile(filePath: string): Promise<boolean> {
  try {
    await access(filePath, fsConstants.R_OK);
    return true;
  } catch {
    return false;
  }
}

async function findInPath(executableNames: string[]): Promise<string | undefined> {
  const pathEnv = process.env["PATH"] ?? "";
  const sep = process.platform === "win32" ? ";" : ":";
  for (const dir of pathEnv.split(sep)) {
    if (!dir) continue;
    for (const name of executableNames) {
      const candidate = path.join(dir, name);
      if (await isReadableFile(candidate)) {
        return candidate;
      }
    }
  }
  return undefined;
}

export async function resolveBinaryPath(binaryPath?: string): Promise<string> {
  if (binaryPath) {
    if (await isReadableFile(binaryPath)) return binaryPath;
    const found = await findInPath([binaryPath]);
    if (found) return found;
    throw new UreValidationError(`Configured URE binary not found: ${binaryPath}`);
  }

  const envBin = process.env["URE_BINARY"];
  if (envBin) {
    if (await isReadableFile(envBin)) return envBin;
    const found = await findInPath([envBin]);
    if (found) return found;
    throw new UreValidationError(`URE_BINARY does not exist: ${envBin}`);
  }

  const cwd = process.cwd();
  for (const rel of [path.join("bin", "ure.exe"), path.join("bin", "ure")]) {
    const candidate = path.join(cwd, rel);
    if (await isReadableFile(candidate)) return candidate;
  }

  const fromPath = await findInPath(["ure.exe", "ure"]);
  if (fromPath) return fromPath;

  throw new UreValidationError(
    "Unable to locate the `ure` binary. Provide binaryPath, set URE_BINARY, build ./bin/ure(.exe), or add `ure` to PATH.",
  );
}

export async function resolveApiToken(
  storage: string,
  explicitToken?: string,
): Promise<string | undefined> {
  if (explicitToken && explicitToken.trim()) {
    return explicitToken.trim();
  }
  const envToken = process.env["URE_API_TOKEN"];
  if (envToken && envToken.trim()) {
    return envToken.trim();
  }
  const tokenFile = path.join(storage, "api.token");
  try {
    const raw = (await readFile(tokenFile, "utf-8")).trim();
    return raw || undefined;
  } catch {
    return undefined;
  }
}

function parseJsonMaybe(text: string): unknown {
  const trimmed = text.trim();
  if (!trimmed) return {};
  return JSON.parse(trimmed);
}

export interface CliTransportOptions {
  storage: string;
  binaryPath?: string;
  timeoutMs?: number;
}

export class CliTransport implements Transport {
  readonly mode = "cli" as const;
  readonly storage: string;
  private readonly binaryPath: string | undefined;
  private resolvedBinary: string | undefined;
  private readonly timeoutMs: number;

  constructor(options: CliTransportOptions) {
    this.storage = options.storage;
    this.binaryPath = options.binaryPath;
    this.timeoutMs = options.timeoutMs ?? 120_000;
  }

  async getBinary(): Promise<string> {
    if (!this.resolvedBinary) {
      this.resolvedBinary = await resolveBinaryPath(this.binaryPath);
    }
    return this.resolvedBinary;
  }

  async requestCli(args: string[]): Promise<unknown> {
    const binary = await this.getBinary();
    const fullArgs = ["--storage", this.storage, "--json", ...args];

    try {
      const { stdout } = await execFileAsync(binary, fullArgs, {
        encoding: "utf-8",
        timeout: this.timeoutMs,
        maxBuffer: 32 * 1024 * 1024,
        windowsHide: true,
      });
      return parseJsonMaybe(stdout);
    } catch (err: unknown) {
      const e = err as {
        code?: number | string;
        stdout?: string;
        stderr?: string;
        message?: string;
      };

      if (typeof e.code === "string") {
        throw new UreError(`Failed to execute URE binary '${binary}': ${e.message ?? e.code}`, {
          cause: err,
        });
      }

      const exitCode = typeof e.code === "number" ? e.code : 1;
      const stdoutText = typeof e.stdout === "string" ? e.stdout.trim() : "";
      const stderrText = typeof e.stderr === "string" ? e.stderr.trim() : "";
      let message = stderrText || stdoutText || e.message || `URE CLI exited with code ${exitCode}`;
      let code: string | undefined;
      let details: unknown;

      for (const candidate of [stdoutText, stderrText]) {
        if (candidate.startsWith("{")) {
          try {
            const parsed = JSON.parse(candidate) as Record<string, unknown>;
            const inner = parsed["error"];
            if (inner && typeof inner === "object") {
              const obj = inner as Record<string, unknown>;
              if (typeof obj["message"] === "string") message = obj["message"];
              if (obj["code"] !== undefined) code = String(obj["code"]);
              details = obj["details"];
            } else if (typeof inner === "string") {
              message = inner;
              if (parsed["code"] !== undefined) code = String(parsed["code"]);
              details = parsed["details"];
            } else if (typeof parsed["message"] === "string") {
              message = parsed["message"];
              if (parsed["code"] !== undefined) code = String(parsed["code"]);
            }
            break;
          } catch {
            // ignore non-JSON output
          }
        }
      }

      throw errorForExitCode(exitCode, message, { code, details, cause: err });
    }
  }

  async requestHttp(method: string, route: string): Promise<unknown> {
    throw new UreValidationError(`HTTP call ${method} ${route} attempted on CLI transport.`);
  }

  async close(): Promise<void> {
    return undefined;
  }
}

export interface HttpTransportOptions {
  endpoint: string;
  storage: string;
  apiToken?: string;
  timeoutMs?: number;
}

export class HttpTransport implements Transport {
  readonly mode = "http" as const;
  readonly endpoint: string;
  readonly storage: string;
  private readonly explicitToken: string | undefined;
  private readonly timeoutMs: number;

  constructor(options: HttpTransportOptions) {
    let parsed: URL;
    try {
      parsed = new URL(options.endpoint);
    } catch {
      throw new UreValidationError(`Invalid URE endpoint URL: ${options.endpoint}`);
    }
    if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
      throw new UreValidationError(
        `Invalid URE endpoint protocol (must be http: or https:): ${options.endpoint}`,
      );
    }
    this.endpoint = options.endpoint.replace(/\/+$/, "");
    this.storage = options.storage;
    this.explicitToken = options.apiToken;
    this.timeoutMs = options.timeoutMs ?? 60_000;
  }

  async requestCli(args: string[]): Promise<unknown> {
    throw new UreValidationError(`CLI call ${args.join(" ")} attempted on HTTP transport.`);
  }

  async requestHttp(
    method: string,
    route: string,
    options: HttpRequestOptions = {},
  ): Promise<unknown> {
    const url = new URL(`${this.endpoint}${route}`);
    if (options.query) {
      for (const [key, value] of Object.entries(options.query)) {
        if (value !== undefined) {
          url.searchParams.set(key, String(value));
        }
      }
    }

    const headers: Record<string, string> = { Accept: "application/json" };
    if (options.auth !== false) {
      const token = await resolveApiToken(this.storage, this.explicitToken);
      if (token) {
        headers["Authorization"] = `Bearer ${token}`;
      }
    }

    let bodyStr: string | undefined;
    if (options.body !== undefined) {
      bodyStr = JSON.stringify(options.body);
      headers["Content-Type"] = "application/json";
    }

    let response: Response;
    try {
      response = await fetch(url, {
        method: method.toUpperCase(),
        headers,
        body: bodyStr,
        signal: AbortSignal.timeout(this.timeoutMs),
      });
    } catch (err: unknown) {
      throw new UreError(`Failed to connect to URE daemon at ${url.toString()}`, { cause: err });
    }

    const rawText = await response.text();
    let parsed: unknown = undefined;
    if (rawText.trim()) {
      try {
        parsed = JSON.parse(rawText);
      } catch {
        if (response.ok) {
          throw new UreError(`URE daemon returned invalid JSON for ${method} ${route}`);
        }
      }
    }

    if (!response.ok) {
      throw errorForHttpResponse(response.status, parsed, rawText.trim());
    }

    return parsed ?? {};
  }

  async close(): Promise<void> {
    return undefined;
  }
}
