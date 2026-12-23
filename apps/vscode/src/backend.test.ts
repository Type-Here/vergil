import { expect, test } from "bun:test";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, statSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import * as path from "node:path";
import { findBackend, seedSharedBinary, sharedBinaryPath } from "./backend";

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

test("the shared cache matches the launcher's paths", () => {
  expect(sharedBinaryPath("0.1.0", { XDG_CACHE_HOME: "/x/cache" }, "linux", "/home/u")).toBe("/x/cache/vergil/bin/0.1.0/vergil");
  expect(sharedBinaryPath("0.1.0", {}, "darwin", "/Users/u")).toBe("/Users/u/.cache/vergil/bin/0.1.0/vergil");
  expect(sharedBinaryPath("0.1.0", { LOCALAPPDATA: "C:\\L" }, "win32", "C:\\U")).toBe("C:\\L\\vergil\\bin\\0.1.0\\vergil.exe");
});

test("copies the bundled binary into the shared cache once", async () => {
  const ext = mkdtempSync(path.join(tmpdir(), "vergil-ext-"));
  const cache = mkdtempSync(path.join(tmpdir(), "vergil-cache-"));
  const env = { XDG_CACHE_HOME: cache };
  // No bundled binary (development install): nothing to do.
  expect(await seedSharedBinary(ext, "0.1.0", env, "linux")).toBeUndefined();
  mkdirSync(path.join(ext, "bin"));
  writeFileSync(path.join(ext, "bin", "vergil"), "v1");
  const target = path.join(cache, "vergil", "bin", "0.1.0", "vergil");
  expect(await seedSharedBinary(ext, "0.1.0", env, "linux")).toBe(target);
  expect(readFileSync(target, "utf8")).toBe("v1");
  if (process.platform !== "win32") expect(statSync(target).mode & 0o111).toBe(0o111);
  // Already there (copied before, or downloaded by the plugin): kept as is.
  writeFileSync(path.join(ext, "bin", "vergil"), "v2");
  expect(await seedSharedBinary(ext, "0.1.0", env, "linux")).toBeUndefined();
  expect(readFileSync(target, "utf8")).toBe("v1");
  expect(existsSync(path.join(cache, "vergil", "bin", "0.2.0"))).toBe(false);
  expect(await seedSharedBinary(ext, "", env, "linux")).toBeUndefined();
});
