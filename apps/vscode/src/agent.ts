// Runs Claude Code in the background to write a guided flow. No vscode import,
// so it can be tested with a stand-in for the claude command.
import { spawn } from "node:child_process";
import { traceCommand } from "../../../ui/logic";

export interface TraceRun {
  root: string;
  /** Development: the plugin is loaded from this folder, not installed. */
  pluginDir?: string;
  cli?: string;
  signal: AbortSignal;
  timeoutMs?: number;
}

/**
 * Exploring needs read access and saving the flow needs the trace tool, so
 * those run without asking. The editing tools are off even if the user's own
 * settings allow them: asking for a flow must never change the code.
 */
export function traceArgs(pluginDir: string | undefined): string[] {
  return [
    "-p", "--output-format", "json", "--no-session-persistence",
    "--allowedTools", "Read,Grep,Glob,mcp__plugin_vergil_vergil__trace",
    "--disallowedTools", "Edit,Write,NotebookEdit",
    ...(pluginDir ? ["--plugin-dir", pluginDir] : []),
  ];
}

/** Resolves with the agent's reply; rejects with a readable reason. */
export function runTrace(query: string, run: TraceRun): Promise<string> {
  const win = process.platform === "win32";
  return new Promise((resolve, reject) => {
    // Windows needs a shell to start claude.cmd; what the user typed goes
    // through stdin, never on the command line.
    const args = traceArgs(run.pluginDir).map((a) => (win && /\s/.test(a) ? `"${a}"` : a));
    const proc = spawn(run.cli ?? "claude", args, { cwd: run.root, shell: win, stdio: "pipe", windowsHide: true });
    let out = "";
    let err = "";
    let stopped: string | undefined;
    const stop = (reason: string) => {
      stopped = reason;
      if (win && proc.pid) spawn("taskkill", ["/pid", String(proc.pid), "/t", "/f"], { windowsHide: true }).on("error", () => proc.kill());
      else proc.kill();
    };
    const onAbort = () => stop("cancelled");
    const timer = setTimeout(() => stop("timed out"), run.timeoutMs ?? 10 * 60_000);
    const done = () => {
      clearTimeout(timer);
      run.signal.removeEventListener("abort", onAbort);
    };
    run.signal.addEventListener("abort", onAbort);
    if (run.signal.aborted) onAbort();
    proc.stdout.setEncoding("utf8").on("data", (d: string) => (out += d));
    proc.stderr.setEncoding("utf8").on("data", (d: string) => (err += d));
    proc.stdin.on("error", () => undefined); // it exited before reading
    proc.stdin.end(traceCommand(query));
    proc.on("error", (e) => {
      done();
      reject(e);
    });
    proc.on("close", (code) => {
      done();
      if (stopped) return reject(new Error(stopped));
      let reply: { result?: string; is_error?: boolean } = {};
      try {
        reply = JSON.parse(out);
      } catch {
        // not JSON: reported below
      }
      if (code === 0 && !reply.is_error && reply.result !== undefined) return resolve(reply.result);
      reject(new Error((reply.result || err.trim() || out.trim() || `claude exited with code ${code}`).slice(0, 400)));
    });
  });
}
