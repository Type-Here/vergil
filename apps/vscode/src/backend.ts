// JSON-RPC client for `vergil serve` (newline-delimited JSON over stdio).
import { ChildProcessWithoutNullStreams, spawn } from "node:child_process";
import { existsSync } from "node:fs";
import * as path from "node:path";
import type { Annotation, Prompt, Resolved, Status } from "./types";

interface Pending {
  resolve: (v: unknown) => void;
  reject: (e: Error) => void;
}

/** Directories from `start` up to the filesystem root. */
function ancestors(start: string): string[] {
  const out: string[] = [];
  for (let dir = path.resolve(start); ; dir = path.dirname(dir)) {
    out.push(dir);
    if (path.dirname(dir) === dir) return out;
  }
}

/**
 * Finds the vergil binary: the explicit setting, then `plugin/build/vergil`
 * in the workspace or any parent folder (development: e.g. examples/demo-repo
 * inside the vergil repository, or the apps/vscode layout), then the binary
 * bundled in a platform VSIX (`bin/`), then the PATH.
 */
export function findBackend(setting: string, workspaceRoot: string, extensionPath = "", platform = process.platform): string {
  if (setting) return setting;
  const exe = platform === "win32" ? "vergil.exe" : "vergil";
  const roots = [...ancestors(workspaceRoot), ...(extensionPath ? ancestors(extensionPath) : [])];
  for (const dir of roots) {
    const candidate = path.join(dir, "plugin", "build", exe);
    if (existsSync(candidate)) return candidate;
  }
  if (extensionPath) {
    const bundled = path.join(extensionPath, "bin", exe);
    if (existsSync(bundled)) return bundled;
  }
  return exe; // resolved through PATH by spawn
}

export class Backend {
  private proc?: ChildProcessWithoutNullStreams;
  private nextId = 1;
  private pending = new Map<number, Pending>();
  private buffer = "";
  private disposed = false;

  private reportedStartFailure = false;

  constructor(
    private readonly binary: string,
    private readonly root: string,
    private readonly log: (line: string) => void,
    private readonly onStartFailure: (message: string) => void = () => {},
    /** Extra environment for the backend, read at every (re)start. */
    private readonly env: () => Record<string, string> = () => ({}),
  ) {}

  start(): void {
    this.log(`starting ${this.binary} serve --root ${this.root}`);
    const proc = spawn(this.binary, ["serve", "--root", this.root], { stdio: "pipe", env: { ...process.env, ...this.env() } });
    this.proc = proc;
    proc.stdout.setEncoding("utf8");
    proc.stdout.on("data", (chunk: string) => this.onData(chunk));
    proc.stderr.setEncoding("utf8");
    proc.stderr.on("data", (chunk: string) => this.log(chunk.trimEnd()));
    proc.on("error", (err) => {
      this.log(`backend error: ${err.message}`);
      this.failAll(err);
      if (this.proc === proc) this.proc = undefined;
      if (!this.reportedStartFailure) {
        this.reportedStartFailure = true; // once per session, not on every retry
        this.onStartFailure(`cannot start "${this.binary}" (${err.message})`);
      }
    });
    proc.on("exit", (code) => {
      this.log(`backend exited (${code})`);
      this.failAll(new Error("vergil backend exited"));
      if (this.proc === proc) this.proc = undefined;
    });
  }

  private onData(chunk: string): void {
    this.buffer += chunk;
    let nl: number;
    while ((nl = this.buffer.indexOf("\n")) >= 0) {
      const line = this.buffer.slice(0, nl);
      this.buffer = this.buffer.slice(nl + 1);
      if (!line.trim()) continue;
      let msg: { id?: number; result?: unknown; error?: { message: string } };
      try {
        msg = JSON.parse(line);
      } catch {
        this.log(`unparsable backend output: ${line.slice(0, 200)}`);
        continue;
      }
      const p = msg.id !== undefined ? this.pending.get(msg.id) : undefined;
      if (!p) continue;
      this.pending.delete(msg.id!);
      if (msg.error) p.reject(new Error(msg.error.message));
      else p.resolve(msg.result);
    }
  }

  private failAll(err: Error): void {
    for (const p of this.pending.values()) p.reject(err);
    this.pending.clear();
  }

  private request<T>(method: string, params?: unknown): Promise<T> {
    if (this.disposed) return Promise.reject(new Error("backend disposed"));
    if (!this.proc) this.start();
    const id = this.nextId++;
    return new Promise<T>((resolve, reject) => {
      this.pending.set(id, { resolve: resolve as (v: unknown) => void, reject });
      this.proc!.stdin.write(JSON.stringify({ jsonrpc: "2.0", id, method, params }) + "\n");
    });
  }

  list(): Promise<Annotation[]> {
    return this.request("annotations/list");
  }

  prompts(): Promise<Prompt[]> {
    return this.request("prompts/list");
  }

  resolve(file: string, text: string): Promise<Resolved[]> {
    return this.request("anchors/resolve", { file, text });
  }

  setStatus(id: string, status: Status): Promise<Annotation> {
    return this.request("annotations/setStatus", { id, status });
  }

  /** Generates the summary and line-by-line notes with the detail model (seconds). */
  detail(id: string): Promise<Annotation> {
    return this.request("annotations/detail", { id });
  }

  restart(): void {
    this.proc?.kill();
    this.proc = undefined;
    this.start();
  }

  dispose(): void {
    this.disposed = true;
    this.failAll(new Error("backend disposed"));
    this.proc?.kill();
  }
}
