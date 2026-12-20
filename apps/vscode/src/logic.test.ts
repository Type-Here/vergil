import { describe, expect, test } from "bun:test";
import { commandUri, explanationMarkdown, groupSessions, nextAnnotation, positionInSession, progress, settingsEnv } from "./logic";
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
  test("escapes model text and links related symbols", () => {
    const a = { ...ann("ann_01", "s"), why: "Because [reasons]", related: [{ symbol: "validateCoupon", file: "src/c.ts", line: 12, relation: "calls" }] };
    const md = explanationMarkdown(a, { state: "aligned", range: { startLine: 4, endLine: 9 }, position: { index: 2, total: 5 } });
    expect(md).toContain("**Added** `A.f` \u00b7 lines 4-9 \u00b7 change 2 of 5");
    expect(md).toContain("Does \\*x\\*");
    expect(md).toContain("Because \\[reasons\\]");
    expect(md).toContain(commandUri("vergil.goToSymbol", "validateCoupon", "src/c.ts", 12));
    expect(md).toContain(commandUri("vergil.approve", "ann_01"));
    expect(md).not.toContain("$(warning)");
  });

  test("shows only the why when there is no summary", () => {
    const { summary: _, ...a } = { ...ann("ann_01", "s"), why: "Keeps it simple" };
    const md = explanationMarkdown(a, { state: "aligned", range: { startLine: 1, endLine: 1 } });
    expect(md).toContain("**Why** Keeps it simple");
    expect(md).not.toContain("undefined");
  });

  test("warns when the code changed", () => {
    const md = explanationMarkdown(ann("ann_01", "s", "approved"), { state: "changed", range: { startLine: 1, endLine: 1 } });
    expect(md).toContain("$(warning) The code changed");
    expect(md).toContain(commandUri("vergil.unapprove", "ann_01"));
  });
});

describe("detail", () => {
  test("offers the detail, then shows notes at the block's current lines", () => {
    const fresh = explanationMarkdown(ann("ann_01", "s"), { state: "aligned", range: { startLine: 10, endLine: 14 } });
    expect(fresh).toContain(`[$(sparkle) Explain in detail](${commandUri("vergil.detail", "ann_01")})`);
    const a: Annotation = {
      ...ann("ann_01", "s"),
      summary: "Adds *two* numbers",
      lineByLine: [{ lines: [1, 1], text: "Declares it" }, { lines: [2, 4], text: "Guards" }],
      detail: { generatedAt: "", model: "claude:haiku", contentHash: "" },
    };
    const md = explanationMarkdown(a, { state: "aligned", range: { startLine: 10, endLine: 14 } });
    expect(md).toContain("Adds \\*two\\* numbers");
    expect(md).toContain("- `10` Declares it\n- `11-13` Guards");
    expect(md).toContain("$(refresh) Explain again");
  });

  test("passes only non-empty settings to the backend", () => {
    const values: Record<string, string> = { language: " Italian ", "detail.provider": "ollama", "detail.model": "" };
    expect(settingsEnv((k) => values[k])).toEqual({ VERGIL_LANGUAGE: "Italian", VERGIL_DETAIL_PROVIDER: "ollama" });
  });
});

