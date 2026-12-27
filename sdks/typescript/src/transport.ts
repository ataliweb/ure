import { execFile } from "node:child_process";
import { readFile, stat } from "node:fs/promises";
import http from "node:http";
import https from "node:https";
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

async function isFile(filePath: string): Promise<boolean> {
  try {
    return (await stat(filePath)).isFile();
  } catch {
    return false;
  }
}

async function findBinary(name: string): Promise<string | undefined> {
  // Windows callers often leave out the extension.
  const names = process.platform === "win32" && !path.extname(name) ? [`${name}.exe`, name] : [name];
  for (const candidate of names) {
    // A bare "ure" would be looked up on PATH instead of being taken from this directory.
    if (await isFile(candidate)) return path.resolve(candidate);
  }
  return findInPath(names);
}

async function findInPath(executableNames: string[]): Promise<string | undefined> {
  const pathEnv = process.env["PATH"] ?? "";
  const sep = process.platform === "win32" ? ";" : ":";
  for (const dir of pathEnv.split(sep)) {
    if (!dir) continue;
    for (const name of executableNames) {
      const candidate = path.join(dir, name);
      if (await isFile(candidate)) {
        return candidate;
      }
    }
  }
  return undefined;
}

export async function resolveBinaryPath(binaryPath?: string): Promise<string> {
  if (binaryPath) {
    const found = await findBinary(binaryPath);
    if (found) return found;
    throw new UreValidationError(`Configured URE binary not found: ${binaryPath}`);
  }

  const envBin = process.env["URE_BINARY"];
  if (envBin) {
    const found = await findBinary(envBin);
    if (found) return found;
    throw new UreValidationError(`URE_BINARY does not exist: ${envBin}`);
  }

  const cwd = process.cwd();
  for (const rel of [path.join("bin", "ure.exe"), path.join("bin", "ure")]) {
    const candidate = path.join(cwd, rel);
    if (await isFile(candidate)) return candidate;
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
    this.timeoutMs = options.timeoutMs ?? 0; // killing the engine mid-operation is worse than waiting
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
        maxBuffer: Infinity, // exceeding it would kill the engine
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
              details = obj["details"] ?? parsed;
            } else if (typeof inner === "string") {
              message = inner;
              if (parsed["code"] !== undefined) code = String(parsed["code"]);
              details = parsed["details"];
            } else {
              message = String(parsed["message"] || parsed["failure_desc"] || message);
              if (parsed["code"] !== undefined) code = String(parsed["code"]);
              details = parsed;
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

// fetch() gives up when no response header arrives within five minutes, and the server then cancels
// the recovery it is running. node:http waits as long as we tell it to.
function sendHttp(
  url: URL,
  method: string,
  headers: Record<string, string>,
  body: string | undefined,
  timeoutMs: number,
): Promise<{ status: number; text: string }> {
  return new Promise((resolve, reject) => {
    const request = url.protocol === "https:" ? https.request : http.request;
    const signal = timeoutMs > 0 ? AbortSignal.timeout(timeoutMs) : undefined;
    const req = request(url, { method, headers, signal, agent: false }, (res) => {
      const chunks: Buffer[] = [];
      res.on("data", (chunk: Buffer) => chunks.push(chunk));
      res.on("end", () =>
        resolve({ status: res.statusCode ?? 0, text: Buffer.concat(chunks).toString("utf-8") }),
      );
      res.on("error", reject);
    });
    req.on("error", reject);
    req.end(body);
  });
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
    this.timeoutMs = options.timeoutMs ?? 0; // as for the CLI: no limit unless the caller sets one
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

    let status: number;
    let rawText: string;
    try {
      const res = await sendHttp(url, method.toUpperCase(), headers, bodyStr, this.timeoutMs);
      status = res.status;
      rawText = res.text;
    } catch (err: unknown) {
      const reason =
        err instanceof Error && err.name === "AbortError"
          ? `timed out after ${this.timeoutMs}ms`
          : `failed: ${err instanceof Error ? err.message : String(err)}`;
      throw new UreError(`URE request ${method} ${url.toString()} ${reason}`, { cause: err });
    }

    const ok = status >= 200 && status < 300;
    let parsed: unknown = undefined;
    if (rawText.trim()) {
      try {
        parsed = JSON.parse(rawText);
      } catch {
        if (ok) {
          throw new UreError(`URE daemon returned invalid JSON for ${method} ${route}`);
        }
      }
    }

    if (!ok) {
      throw errorForHttpResponse(status, parsed, rawText.trim());
    }

    return parsed ?? {};
  }

  async close(): Promise<void> {
    return undefined;
  }
}
