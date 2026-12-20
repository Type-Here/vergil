import { describe, expect, test } from "bun:test";
import { claudeInstallCommand, codexInstallCommand, withCodexApproval, commandUri, parseVersion, withVergilIgnored, explanationMarkdown, fmt, groupSessions, itemState, lineSteps, nextAnnotation, positionInSession, progress, settingsEnv, sidebarGroups, type T } from "./logic";
import type { Annotation } from "./types";

function ann(id: string, session: string, status: Annotation["status"] = "pending"): Annotation {
  return {
    id, sessionId: session, status, createdAt: `2026-12-20T10:00:${id.slice(-2)}Z`, kind: "added", summary: "Does *x*",
    anchor: { file: "src/a.ts", symbol: "A.f", range: { startLine: 1, endLine: 2 } },
  };
}

describe("sessions", () => {
  const all = [ann("ann_10", "old"), ann("ann_21", "new", "approved"), ann("ann_22", "new"), ann("ann_23", "new"), ann("ann_11", "old")];
  const sessions = groupSessions(all);

  test("newest session first, annotations oldest first", () => {
    expect(sessions.map((s) => s.id)).toEqual(["new", "old"]);
    expect(sessions[0]!.annotations.map((a) => a.id)).toEqual(["ann_21", "ann_22", "ann_23"]);
    expect(progress(sessions[0]!)).toEqual({ approved: 1, total: 3 });
    expect(positionInSession(sessions, "ann_23")).toEqual({ index: 3, total: 3 });
  });

  test("next skips approved and wraps around", () => {
    expect(nextAnnotation(sessions)?.id).toBe("ann_22");
    expect(nextAnnotation(sessions, "ann_22")?.id).toBe("ann_23");
    expect(nextAnnotation(sessions, "ann_23")?.id).toBe("ann_22");
    expect(nextAnnotation(sessions, "ann_10")?.id).toBe("ann_11");
    expect(nextAnnotation([{ id: "s", startedAt: "", annotations: [ann("ann_30", "s", "approved")] }])).toBeUndefined();
  });
});

describe("markdown", () => {
  test("lays out the card: badge, symbol, why, related, actions", () => {
    const a = { ...ann("ann_01", "s"), why: "Because [reasons]", related: [{ symbol: "validateCoupon", file: "src/c.ts", line: 12, relation: "calls" }] };
    const md = explanationMarkdown(a, { state: "aligned", range: { startLine: 4, endLine: 9 }, position: { index: 2, total: 5 } });
    expect(md).toContain("&nbsp;Added&nbsp;</span> `A.f` \u00b7 lines 4-9 \u00b7 Change 2 of 5");
    expect(md).toContain("### Does \\*x\\*");
    expect(md).toContain("WHY</span> &nbsp; Because \\[reasons\\]");
    expect(md).toContain(commandUri("vergil.goToSymbol", "validateCoupon", "src/c.ts", 12));
    expect(md).toContain(commandUri("vergil.lines", "ann_01"));
    expect(md).toContain(commandUri("vergil.approve", "ann_01"));
    expect(md).not.toContain("$(warning)");
  });

  test("shows only the why when there is no summary", () => {
    const { summary: _, ...a } = { ...ann("ann_01", "s"), why: "Keeps it simple" };
    const md = explanationMarkdown(a, { state: "aligned", range: { startLine: 1, endLine: 1 } });
    expect(md).toContain("Keeps it simple");
    expect(md).not.toContain("###");
    expect(md).not.toContain("undefined");
  });

  test("warns when the code or the detail changed, translated", () => {
    const it: T = (m, ...args) => fmt(({ "Regenerate": "Rigenera", "lines {0}-{1}": "righe {0}-{1}" } as Record<string, string>)[m] ?? m, ...args);
    const a: Annotation = { ...ann("ann_01", "s", "approved"), detail: { generatedAt: "", model: "m", contentHash: "" } };
    const md = explanationMarkdown(a, { state: "changed", range: { startLine: 1, endLine: 3 }, detailStale: true, t: it });
    expect(md).toContain("$(warning) The code changed");
    expect(md).toContain(`[Rigenera](${commandUri("vergil.detail", "ann_01")})`);
    expect(md).toContain("righe 1-3");
    expect(md).toContain(commandUri("vergil.unapprove", "ann_01"));
  });

  test("removed code has no line-by-line action", () => {
    const md = explanationMarkdown({ ...ann("ann_01", "s"), kind: "removed" }, { state: "aligned", range: { startLine: 1, endLine: 1 } });
    expect(md).not.toContain("vergil.lines");
  });
});

describe("sidebar", () => {
  test("groups by request with the prompt as title", () => {
    const a1 = { ...ann("ann_41", "s1"), promptId: "p1" };
    const a2 = { ...ann("ann_42", "s1", "approved"), promptId: "p1" };
    const a3 = { ...ann("ann_43", "s1"), promptId: "p2" };
    const sessions = groupSessions([a1, a2, a3], [{ id: "p1", sessionId: "s1", text: "Add coupons\nand more", timestamp: "" }]);
    expect(sessions.map((s) => [s.id, s.title])).toEqual([["p2", ""], ["p1", "Add coupons"]]);
    const groups = sidebarGroups(sessions, () => undefined, "ann_41", fmt);
    expect(groups[1]!.caption).toBe("1 of 2 changes approved");
    expect(groups[1]!.items.map((i) => [i.state, i.current])).toEqual([["toRead", true], ["approved", false]]);
    expect(groups[0]!.title).toStartWith("Changes of ");
    expect(groups[0]!.items[0]!.state).toBe("waiting");
  });

  test("stale wins over approval", () => {
    expect(itemState(ann("ann_01", "s", "approved"), { id: "ann_01", range: { startLine: 1, endLine: 1 }, state: "changed" }, false)).toBe("stale");
  });

  test("line steps follow the block's current position", () => {
    const a: Annotation = { ...ann("ann_01", "s"), lineByLine: [{ lines: [1, 1], text: "Sig" }, { lines: [5, 7], text: "Guard" }] };
    expect(lineSteps(a, 44)).toEqual([
      { label: ":44", text: "Sig", range: [44, 44] },
      { label: ":48-50", text: "Guard", range: [48, 50] },
    ]);
  });

  test("passes only non-empty settings to the backend", () => {
    const values: Record<string, string> = { language: " Italian ", "detail.provider": "ollama", "detail.model": "" };
    expect(settingsEnv((k) => values[k])).toEqual({ VERGIL_LANGUAGE: "Italian", VERGIL_DETAIL_PROVIDER: "ollama" });
  });
});

describe("connect", () => {
  test("picks the install command by Claude Code version", () => {
    expect(parseVersion("2.1.353 (Claude Code)")).toEqual([2, 1, 353]);
    expect(claudeInstallCommand([2, 1, 353])).toBe("claude plugin install vergil --marketplace Type-Here/vergil");
    expect(claudeInstallCommand([2, 1, 200])).toBe("claude plugin marketplace add Type-Here/vergil; claude plugin install vergil@vergil");
    expect(claudeInstallCommand(undefined)).toContain("marketplace add");
  });

  test("adds .vergil/ to .gitignore once", () => {
    expect(withVergilIgnored(undefined)).toContain(".vergil/\n");
    expect(withVergilIgnored("node_modules/")).toStartWith("node_modules/\n# Vergil");
    for (const already of ["dist/\n.vergil/\n", "/.vergil\n", ".vergil/**\n"]) expect(withVergilIgnored(already)).toBeUndefined();
  });
});

describe("codex", () => {
  test("installs from the same marketplace", () => {
    expect(codexInstallCommand()).toBe("codex plugin marketplace add Type-Here/vergil; codex plugin add vergil@vergil");
  });

  test("appends the approval table once", () => {
    const next = withCodexApproval('model = "x"\n')!;
    expect(next).toBe('model = "x"\n\n# Vergil: record explanations without an approval prompt (it only writes .vergil/)\n[plugins."vergil@vergil".mcp_servers.vergil.tools.annotate]\napproval_mode = "approve"\n');
    expect(withCodexApproval(next)).toBeUndefined();
    expect(withCodexApproval(undefined)).toStartWith("# Vergil");
  });
});
