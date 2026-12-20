import { expect, test } from "bun:test";
import { mkdirSync, mkdtempSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import * as path from "node:path";
import { findBackend } from "./backend";

test("finds plugin/build/vergil in a parent of the workspace", () => {
  const repo = mkdtempSync(path.join(tmpdir(), "vergil-"));
  const bin = path.join(repo, "plugin", "build", process.platform === "win32" ? "vergil.exe" : "vergil");
  mkdirSync(path.dirname(bin), { recursive: true });
  writeFileSync(bin, "");
  const workspace = path.join(repo, "examples", "demo-repo");
  mkdirSync(workspace, { recursive: true });
  expect(findBackend("", workspace)).toBe(bin);
  expect(findBackend("", "/nonexistent/ws", path.join(repo, "apps", "vscode"))).toBe(bin);
  expect(findBackend("/custom/vergil", workspace)).toBe("/custom/vergil");
});

test("uses the binary bundled in a platform VSIX", () => {
  const ext = mkdtempSync(path.join(tmpdir(), "vergil-ext-"));
  const bin = path.join(ext, "bin", "vergil.exe");
  mkdirSync(path.dirname(bin), { recursive: true });
  writeFileSync(bin, "");
  expect(findBackend("", "/nonexistent/ws", ext, "win32")).toBe(bin);
  expect(findBackend("", "/nonexistent/ws", ext, "linux")).toBe("vergil");
});
