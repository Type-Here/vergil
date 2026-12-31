import { expect, test } from "bun:test";
import { chmodSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { traceArgs } from "../../../ui/logic";
import { runTrace } from "./agent";

function fake(script: string): { root: string; cli: string } {
  const root = mkdtempSync(join(tmpdir(), "vergil-agent-"));
  const cli = join(root, "claude");
  writeFileSync(cli, `#!/bin/sh\n${script}\n`);
  chmodSync(cli, 0o755);
  return { root, cli };
}
const signal = () => new AbortController().signal;

test("the request goes through stdin and the reply comes back", async () => {
  const f = fake(`cat > asked; echo '{"result":"Ready.","is_error":false}'`);
  expect(await runTrace('the "$(id)" flow', { ...f, signal: signal() })).toBe("Ready.");
  expect(readFileSync(join(f.root, "asked"), "utf8")).toBe(`/vergil:trace "the '$(id)' flow"`);
});

test("failures carry the reason", async () => {
  expect(runTrace("x", { ...fake(`echo '{"result":"Not logged in","is_error":true}'; exit 1`), signal: signal() })).rejects.toThrow("Not logged in");
  expect(runTrace("x", { ...fake("echo broken >&2; exit 2"), signal: signal() })).rejects.toThrow("broken");
  expect(runTrace("x", { root: tmpdir(), cli: "/nonexistent/claude", signal: signal() })).rejects.toThrow("ENOENT");
});

test("it can be cancelled", async () => {
  const abort = new AbortController();
  const run = runTrace("x", { ...fake("exec sleep 30"), signal: abort.signal });
  setTimeout(() => abort.abort(), 50);
  expect(run).rejects.toThrow("cancelled");
  await run.catch(() => undefined);
});

test("editing tools are off, the plugin folder only in development", () => {
  expect(traceArgs(undefined).join(" ")).toContain("--disallowedTools Edit,Write,NotebookEdit");
  expect(traceArgs(undefined)).not.toContain("--plugin-dir");
  expect(traceArgs("/p").slice(-2)).toEqual(["--plugin-dir", "/p"]);
});
