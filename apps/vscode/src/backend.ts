// JSON-RPC client for `vergil serve` (newline-delimited JSON over stdio).
import { ChildProcessWithoutNullStreams, spawn } from "node:child_process";
import { existsSync, promises as fsp } from "node:fs";
import { homedir } from "node:os";
import * as path from "node:path";
import type { History, Annotation, CodeDetail, DetailCheck, ExplanationLevel, Overview, Prompt, QA, Range, Trace, TraceSummary, Related, Resolved, SetupStatus, Status } from "../../../ui/types";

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

/**
 * The per-user cache the agent plugin's launcher reads the binary from
 * (plugin/bin/vergil and fetch.ps1): one copy per version, shared by every
 * agent.
 */
export function sharedBinaryPath(version: string, env: NodeJS.ProcessEnv = process.env, platform = process.platform, home = homedir()): string {
  if (platform === "win32") {
    const local = env.LOCALAPPDATA || path.join(home, "AppData", "Local");
    return path.win32.join(local, "vergil", "bin", version, "vergil.exe");
  }
  const cache = env.XDG_CACHE_HOME || path.join(home, ".cache");
  return path.posix.join(cache, "vergil", "bin", version, "vergil");
}

/**
 * Copies the binary bundled in a platform VSIX into the shared cache, unless
 * a copy of that version is already there, so the agent plugin does not
 * download it again. Returns the copied path, or undefined when there was
 * nothing to do. The copy goes through a temporary file: a launcher starting
 * meanwhile never runs a partial binary.
 */
export async function seedSharedBinary(extensionPath: string, version: string, env: NodeJS.ProcessEnv = process.env, platform = process.platform, home = homedir()): Promise<string | undefined> {
  const exe = platform === "win32" ? "vergil.exe" : "vergil";
  const bundled = path.join(extensionPath, "bin", exe);
  const target = sharedBinaryPath(version, env, platform, home);
  if (!version || !existsSync(bundled) || existsSync(target)) return undefined;
  await fsp.mkdir(path.dirname(target), { recursive: true });
  const tmp = `${target}.copy-${process.pid}-${Date.now()}`;
  try {
    await fsp.copyFile(bundled, tmp);
    await fsp.chmod(tmp, 0o755);
    await fsp.rename(tmp, target);
  } catch (e) {
    await fsp.rm(tmp, { force: true });
    if (existsSync(target)) return undefined; // another window was faster
    throw e;
  }
  return target;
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

  /** What each annotated block of a file calls and who calls it, by annotation id. */
  related(file: string, text: string): Promise<Record<string, Related[]>> {
    return this.request("annotations/related", { file, text });
  }

  /** Explains the function or type that contains a line (cached by content). */
  explainSymbol(file: string, text: string, line: number, regenerate = false): Promise<CodeDetail> {
    return this.request("symbols/explain", { file, text, line, regenerate });
  }

  /** Asks the detail model about some lines; with an annotation id the answer is stored in it. */
  ask(p: { id?: string; file: string; text: string; block: Range; step: Range; symbol: string; question: string }): Promise<QA> {
    return this.request("lines/ask", p);
  }

  traces(): Promise<TraceSummary[]> {
    return this.request("traces/list");
  }

  /** A trace with every step located in the files as they are now. */
  trace(id: string): Promise<Trace> {
    return this.request("traces/get", { id });
  }

  /** Removes explanations; the code and the recorded edits stay. */
  deleteAnnotations(ids: string[]): Promise<{ deleted: number }> {
    return this.request("annotations/delete", { ids });
  }

  deleteTrace(id: string): Promise<boolean> {
    return this.request("traces/delete", { id });
  }

  /** Writes the path followed (step ids) as a CodeTour file; returns its project path. */
  exportTrace(id: string, path: string[]): Promise<{ path: string }> {
    return this.request("traces/export", { id, path });
  }

  importTour(file: string): Promise<TraceSummary> {
    return this.request("traces/import", { file });
  }

  setupStatus(): Promise<SetupStatus> {
    return this.request("setup/status");
  }

  /** Makes a minimal request to the detail model (seconds). */
  testDetail(): Promise<DetailCheck> {
    return this.request("setup/testDetail");
  }

  prompts(): Promise<Prompt[]> {
    return this.request("prompts/list");
  }

  resolve(file: string, text: string): Promise<Resolved[]> {
    return this.request("anchors/resolve", { file, text });
  }

  setStatus(id: string, status: Status, feedback?: string): Promise<Annotation> {
    return this.request("annotations/setStatus", { id, status, feedback });
  }

  history(file: string, text: string, line: number): Promise<History> {
    return this.request("history/at", { file, text, line });
  }

  /** Returns the updated ones; explanations removed meanwhile are left out. */
  setStatuses(ids: string[], status: Status): Promise<Annotation[]> {
    return this.request("annotations/setStatus", { ids, status });
  }

  /** Writes a new comprehension question with the detail model (seconds). */
  quiz(id: string): Promise<Annotation> {
    return this.request("annotations/quiz", { id });
  }

  answerQuiz(id: string, index: number, choice: number): Promise<Annotation> {
    return this.request("annotations/answerQuiz", { id, index, choice });
  }

  /** Step mode: the agent stops at each change until the user answers. */
  /** Slow: asks the detail model, unless the answer is cached. */
  requestOverview(ids: string[], regenerate = false): Promise<Overview> {
    return this.request("overview/request", { ids, regenerate });
  }

  /** The class or type around line (1-based), or the whole file with line 0. Slow. */
  fileOverview(file: string, text: string, line: number, regenerate = false): Promise<Overview> {
    return this.request("overview/file", { file, text, line, regenerate });
  }

  setExplanations(level: ExplanationLevel): Promise<{ level: string }> {
    return this.request("explanations/set", { level });
  }

  setWhysToAgent(enabled: boolean): Promise<{ enabled: boolean }> {
    return this.request("whysToAgent/set", { enabled });
  }

  stepMode(): Promise<{ enabled: boolean }> {
    return this.request("step/get");
  }

  setStepMode(enabled: boolean): Promise<{ enabled: boolean }> {
    return this.request("step/set", { enabled });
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
