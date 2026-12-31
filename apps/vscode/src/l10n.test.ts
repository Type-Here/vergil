import { describe, expect, test } from "bun:test";
import { existsSync, readFileSync, readdirSync } from "node:fs";
import { join } from "node:path";

// Every string passed to t(...) needs an Italian translation, and the
// manifest placeholders need an entry in both package.nls files.
const root = join(import.meta.dir, "..");
/** Sources whose t("...") calls use the shared bundle: VS Code, the shared UI and JetBrains. */
function sources(): string[] {
  const kotlin = join(root, "../jetbrains/src/main/kotlin");
  const more = existsSync(kotlin) ? (readdirSync(kotlin, { recursive: true }) as string[]).filter((f) => f.endsWith(".kt")).map((f) => join("../jetbrains/src/main/kotlin", f)) : [];
  return ["src/extension.ts", "../../ui/logic.ts", "../../ui/jetbrains.ts", ...more];
}
const read = (p: string) => readFileSync(join(root, p), "utf8");

function messages(): Set<string> {
  const keys = new Set<string>();
  for (const file of sources()) {
    for (const m of read(file).matchAll(/\b(?:t|VergilAction|LineStepAction)\(\s*("(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*')/g)) {
      const lit = m[1]!;
      keys.add(lit.startsWith("'") ? lit.slice(1, -1).replace(/\\'/g, "'") : JSON.parse(lit));
    }
  }
  return keys;
}

describe("l10n", () => {
  test("every message has an Italian translation", () => {
    const it = JSON.parse(read("l10n/bundle.l10n.it.json")) as Record<string, string>;
    expect([...messages()].filter((k) => !(k in it))).toEqual([]);
    expect(Object.keys(it).filter((k) => !messages().has(k))).toEqual([]);
  });

  test("manifest placeholders exist in both languages", () => {
    const used = [...read("package.json").matchAll(/"%([\w.]+)%"/g)].map((m) => m[1]!);
    for (const file of ["package.nls.json", "package.nls.it.json"]) {
      const nls = JSON.parse(read(file)) as Record<string, string>;
      expect(used.filter((k) => !(k in nls))).toEqual([]);
    }
  });
});
