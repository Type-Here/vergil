import { describe, expect, test } from "bun:test";
import { skippedNote, overviewView, requestMarkdown, vergilSharing, withVergilSharing, currentQuiz, quizView, awaiting, stepView, traceCommand, traceCardMarkdown, traceItems, traceMap, traceView, previousAnnotation, historyView, bulkApproval, filterView, checklist, emptyChecklists, setupView, claudeInstallCommand, codexInstallCommand, withCodexApproval, commandUri, parseVersion, withVergilIgnored, explanationMarkdown, fmt, groupSessions, itemState, lineSteps, nextAnnotation, positionInSession, progress, settingsEnv, sidebarGroups, type T } from "../../../ui/logic";
import type { Annotation } from "../../../ui/types";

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

  test("previous goes back and wraps around", () => {
    expect(previousAnnotation(sessions, "ann_22")?.id).toBe("ann_21");
    expect(previousAnnotation(sessions, "ann_21")?.id).toBe("ann_23");
    expect(previousAnnotation([])).toBeUndefined();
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

  test("says why a block recorded by Vergil has no why", () => {
    const { summary: _, ...a } = { ...ann("ann_01", "s"), why: "", skipped: "trivial" as const };
    const md = explanationMarkdown(a, { state: "aligned", range: { startLine: 1, endLine: 1 } });
    expect(md).toContain("$(info) Obvious change \\(import, comment or spacing\\)");
    expect(md).not.toContain("WHY");
    const off = explanationMarkdown({ ...a, skipped: "off" }, { state: "aligned", range: { startLine: 1, endLine: 1 } });
    expect(off).toContain("Explanations are off");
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

  test("shows the backend's related symbols, translated", () => {
    const it: T = (m, ...args) => fmt(({ calls: "chiama", "called by": "chiamata da" } as Record<string, string>)[m] ?? m, ...args);
    const md = explanationMarkdown(ann("ann_01", "s"), {
      state: "aligned",
      range: { startLine: 1, endLine: 1 },
      related: [
        { symbol: "validateCoupon", file: "src/orders/coupon.ts", line: 39, relation: "calls" },
        { symbol: "OrderService.checkout", file: "src/orders/service.ts", line: 15, relation: "called-by" },
      ],
      t: it,
    });
    expect(md).toContain(`[chiama \`validateCoupon\` coupon\\.ts:39](${commandUri("vergil.goToSymbol", "validateCoupon", "src/orders/coupon.ts", 39)})`);
    expect(md).toContain("[chiamata da `OrderService.checkout` service\\.ts:15]");
    expect(md).toContain(`[$(sparkle)](${commandUri("vergil.explainAt", "src/orders/coupon.ts", 39)} "Explain")`);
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
    const withQa = { ...a, qa: [{ lines: [6, 6] as [number, number], question: "why?", answer: "because", model: "m", at: "" }] };
    expect(lineSteps(withQa, 44)).toEqual([
      { label: ":44", text: "Sig", range: [44, 44], qa: [] },
      { label: ":48-50", text: "Guard", range: [48, 50], qa: [{ question: "why?", answer: "because" }] },
    ]);
  });

  test("passes only non-empty settings to the backend", () => {
    const values: Record<string, string> = { language: " Italian ", "detail.provider": "ollama", "detail.model": "" };
    expect(settingsEnv((k) => values[k])).toEqual({ VERGIL_LANGUAGE: "Italian", VERGIL_DETAIL_PROVIDER: "ollama" });
  });
});

describe("priorities", () => {
  const p = (id: string, over: Partial<Annotation>): Annotation => ({ ...ann(id, "s"), ...over });
  const list = [
    p("ann_01", { priority: "low", skipped: "trivial" }),
    p("ann_02", { priority: "normal", status: "approved" }),
    p("ann_03", { priority: "high", tags: ["assumption"], check: "Amounts are in *cents*" }),
    p("ann_04", { priority: "high", kind: "removed", status: "read" }),
    p("ann_05", { status: "changes" }), // no priority: an older backend
  ];
  const sessions = groupSessions(list);
  const none = () => undefined;

  test("lists what to verify first and folds the obvious changes", () => {
    const g = sidebarGroups(sessions, none, undefined, fmt)[0]!;
    expect(g.items.map((i) => i.id)).toEqual(["ann_03", "ann_04", "ann_02", "ann_05"]);
    expect(g.items[0]).toMatchObject({ tags: [{ id: "assumption", label: "assumption" }], check: "Amounts are in *cents*", reason: undefined });
    expect(g.items[1]!.reason).toBe("removed code");
    expect(g.obvious).toMatchObject({ label: "1 obvious change", open: false, canApprove: true });
    expect(sidebarGroups(sessions, none, "ann_01", fmt)[0]!.obvious!.open).toBe(true);
    expect(nextAnnotation(sessions)?.id).toBe("ann_03"); // Next follows the list
    expect(positionInSession(sessions, "ann_01")).toEqual({ index: 5, total: 5 });
  });

  test("filters", () => {
    const stale = (a: Annotation) => ({ id: a.id, range: a.anchor.range, state: a.id === "ann_02" ? ("changed" as const) : ("aligned" as const) });
    const ids = (f: "toRead" | "toVerify" | "stale") => sidebarGroups(sessions, stale, undefined, fmt, f)[0]!.items.map((i) => i.id);
    expect(ids("toRead")).toEqual(["ann_03", "ann_04", "ann_05", "ann_01"]);
    expect(ids("toVerify")).toEqual(["ann_03"]);
    expect(ids("stale")).toEqual(["ann_02"]);
    expect(filterView(sessions, stale, "toVerify", fmt).map((f) => f.label)).toEqual(["All", "To read 4", "To verify 1", "Not aligned"]);
    const older = groupSessions([...list, { ...ann("ann_00", "old", "approved") }]);
    expect(sidebarGroups(older, none, undefined, fmt, "toRead")).toHaveLength(1); // empty older requests are left out
  });

  test("approving all asks about tagged changes never opened", () => {
    const all = bulkApproval(sessions[0]!, false);
    expect(all.ids).toEqual(["ann_03", "ann_04", "ann_01"]); // not the one with a correction requested
    expect(all.unopened.map((a) => a.id)).toEqual(["ann_03"]);
    expect(bulkApproval(sessions[0]!, true)).toEqual({ ids: ["ann_01"], unopened: [] });
  });

  test("the card and the export show the tags and what to check", () => {
    const md = explanationMarkdown({ ...list[2]!, why: "Simple" }, { state: "aligned", range: { startLine: 1, endLine: 2 } });
    expect(md).toContain("**Amounts are in \\*cents\\***");
    expect(md.indexOf("cents")).toBeLessThan(md.indexOf("Simple"));
    expect(requestMarkdown(sessions[0]!, none, fmt)).toContain("To verify (assumption): Amounts are in *cents*");
  });
});

describe("history", () => {
  const entry = (a: Annotation, state: "aligned" | "changed", request?: string) => ({ annotation: a, range: a.anchor.range, state, request });
  const now = { ...ann("ann_02", "s", "approved"), why: "Rounds", approvedAt: "2026-12-30T10:00:00Z", approvedBy: "Ann", tags: ["edge-case" as const], check: "Halves" };
  const type = { ...ann("ann_01", "s"), why: "", skipped: "off" as const, anchor: { ...now.anchor, symbol: "A" } };
  const data = { file: "src/a.ts", line: 4, symbol: "A.f", entries: [entry(now, "aligned", "Round it"), entry(type, "changed")] };

  test("lists the whys with their request, approval and state", () => {
    const v = historyView({ file: "src/a.ts", line: 4, loading: false, data }, (id) => [now, type].find((a) => a.id === id), fmt);
    expect(v).toMatchObject({ title: "A.f", where: "a.ts:4", caption: "2 explanations, newest first" });
    expect(v.items[0]).toMatchObject({ why: "Rounds", request: "Round it", symbol: undefined, approved: true, changed: undefined, check: "Halves" });
    expect(v.items[0]!.approval).toStartWith("approved by Ann on ");
    expect(v.items[1]).toMatchObject({ symbol: "A", why: undefined, approval: "not approved", changed: "the code changed since" });
    expect(v.items[1]!.note).toContain("Explanations are off");
  });

  test("leaves out explanations removed meanwhile", () => {
    expect(historyView({ file: "src/a.ts", line: 4, loading: false, data }, () => undefined, fmt).items).toEqual([]);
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

describe("setup", () => {
  const status = (over: Partial<import("../../../ui/types").SetupStatus> = {}): import("../../../ui/types").SetupStatus => ({
    version: "0.1.0", root: "/p", userFile: "/u.json", projectFile: "/p/.vergil/config.json",
    language: { value: "", source: "default" },
    explanations: { value: "always", source: "default" },
    detailProvider: { value: "claude", source: "default" },
    detailModel: { value: "haiku", source: "default" },
    agents: [
      { id: "claude", name: "Claude Code", cli: true, connected: false },
      { id: "codex", name: "Codex CLI", cli: false, connected: false },
    ],
    ...over,
  });

  test("nothing connected: open, with a connect action", () => {
    const v = setupView(status(), fmt);
    expect(v.open).toBe(true);
    expect(v.agents[0]).toMatchObject({ value: "not connected", action: { message: { type: "connect", agent: "claude" } } });
    expect(v.agents[1]).toMatchObject({ value: "not installed", state: "off" });
    expect(v.settings[0]).toMatchObject({ value: "the language you write to the agent in", note: "default" });
    expect(v.settings[1]).toMatchObject({ label: "Explanations", value: "every change", action: { message: { type: "explanations" } } });
    expect(v.settings[2]).toMatchObject({ value: "claude \u00b7 haiku", action: { message: { type: "testDetail" } } });
    const whys = (v: ReturnType<typeof setupView>) => v.settings.find((r) => r.label === "Whys to the agent");
    expect(whys(v)).toMatchObject({ value: "off", action: { message: { type: "whysToAgent", on: true } } });
    expect(whys(setupView(status({ whysToAgent: { value: "on", source: "project file" } }), fmt))).toMatchObject({ value: "on", action: { message: { on: false } } });
    const essential = setupView(status({ explanations: { value: "essential", source: "project file" } }), fmt);
    expect(essential.settings[1]).toMatchObject({ value: "only what is not obvious", note: "project file" });
  });

  test("connected: closed; Codex approval and test results", () => {
    const st = status({ agents: [{ id: "codex", name: "Codex CLI", cli: true, connected: true, needsApproval: true }], language: { value: "Italian", source: "project file" } });
    const v = setupView(st, fmt, { test: { ok: true, model: "claude:haiku", millis: 1758 } });
    expect(v.open).toBe(true); // approval missing
    expect(v.agents[0]).toMatchObject({ state: "warn", action: { message: { type: "allowCodex" } } });
    expect(v.test).toEqual({ state: "ok", text: "claude:haiku answered in 1.8 s" });
    const ok = setupView(status({ agents: [{ id: "claude", name: "Claude Code", cli: true, connected: true, version: "0.1.0" }] }), fmt);
    expect(ok.open).toBe(false);
    expect(ok.agents[0]).toMatchObject({ value: "connected", note: "plugin 0.1.0", state: "ok" });
    expect(setupView(status(), fmt, { devPlugin: "dev" }).open).toBe(false);
    expect(setupView(status(), fmt, { test: { ok: false, millis: 1, error: "claude not found" } }).test).toEqual({ state: "error", text: "claude not found" });
  });
});

describe("agent checklist", () => {
  const steps = (...states: ("ok" | "wait" | "fail")[]) => (["plugin", "hook", "mcp", "explained"] as const).slice(0, states.length).map((id, i) => ({ id, state: states[i]! }));
  const agent = (over: Partial<import("../../../ui/types").SetupAgent>): import("../../../ui/types").SetupAgent => ({ id: "claude", name: "Claude Code", cli: true, connected: true, version: "0.1.0", ...over });
  const view = (a: import("../../../ui/types").SetupAgent) =>
    setupView({ version: "0.1.0", root: "/p", userFile: "", projectFile: "", language: { value: "", source: "default" }, explanations: { value: "always", source: "default" }, detailProvider: { value: "off", source: "default" }, detailModel: { value: "", source: "default" }, agents: [a] }, fmt);

  test("says what to do next until the first explanation", () => {
    expect(checklist(agent({}), "/p", fmt)).toBeUndefined(); // an older backend, or no plugin
    expect(checklist(agent({ steps: steps("ok", "wait", "wait", "wait") }), "/p", fmt)!.hint).toContain("Start Claude Code in /p");
    expect(checklist(agent({ id: "codex", steps: steps("ok", "wait", "wait", "wait") }), "/p", fmt)!.hint).toContain("/hooks");
    expect(checklist(agent({ steps: steps("ok", "ok", "ok", "wait") }), "/p", fmt)!.hint).toStartWith("Ask the agent");
    const waiting = view(agent({ steps: steps("ok", "ok", "ok", "wait") }));
    expect(waiting.open).toBe(false); // nothing is broken
    expect(waiting.agents[0]).toMatchObject({ state: "ok", checklist: { problem: false } });
    expect(view(agent({ steps: steps("ok", "ok", "ok", "ok") })).agents[0]!.checklist).toBeUndefined();
  });

  test("the empty list leaves out waiting agents once one works", () => {
    const done = agent({ steps: steps("ok", "ok", "ok", "ok") });
    const waiting = agent({ id: "codex", name: "Codex CLI", steps: steps("ok", "wait", "wait", "wait") });
    const st = (...agents: import("../../../ui/types").SetupAgent[]) => ({ root: "/p", agents }) as import("../../../ui/types").SetupStatus;
    expect(emptyChecklists(st(agent({ steps: waiting.steps }), waiting), fmt)).toHaveLength(2);
    expect(emptyChecklists(st(done, waiting), fmt)).toEqual([]);
    expect(emptyChecklists(st(done, { ...waiting, problem: "hooksSilent" }), fmt)).toHaveLength(1);
  });

  test("a broken chain opens the setup and explains itself", () => {
    const v = view(agent({ steps: steps("ok", "ok", "fail", "wait"), problem: "mcpSilent" }));
    expect(v.open).toBe(true);
    expect(v.agents[0]).toMatchObject({ state: "warn", checklist: { problem: true } });
    expect(v.agents[0]!.checklist!.hint).toContain("/mcp");
    const old = view(agent({ steps: steps("ok", "ok", "ok", "ok"), problem: "pluginOld" }));
    expect(old.agents[0]!.checklist!.action!.message).toEqual({ type: "updatePlugin", agent: "claude" });
  });
});

describe("flows", () => {
  const step = (id: string, symbol: string, next: { to: string; condition?: string }[] = [], verified = true) => ({
    id, text: `${symbol} text`, next, verified, state: (verified ? "aligned" : "lost") as "aligned" | "lost",
    anchor: { file: `src/${symbol}.ts`, symbol, range: { startLine: 3, endLine: 9 } }, range: { startLine: 3, endLine: 9 },
  });
  // s1 -> s2 -> {valid: s3 -> s5, expired: s4 -> s5}: two paths join at s5.
  const tr: import("../../../ui/types").Trace = {
    id: "trc_1", title: "Checkout", query: "checkout", source: "agent", entry: "s1",
    steps: [
      step("s1", "checkout", [{ to: "s2" }]),
      step("s2", "validate", [{ to: "s3", condition: "valid" }, { to: "s4", condition: "expired" }]),
      step("s3", "discount", [{ to: "s5" }]),
      step("s4", "error", [{ to: "s5" }], false),
      step("s5", "save"),
    ],
  };

  test("nested map with a link where paths join", () => {
    const map = traceMap(tr, "s2", new Set(["s1", "s2"]));
    expect(map.map((n) => [n.kind, n.id, n.n])).toEqual([["step", "s1", 1], ["step", "s2", 2]]);
    const s2 = map[1]!;
    if (s2.kind !== "step") throw new Error();
    expect(s2.state).toBe("current");
    expect(s2.branches!.map((b) => b.condition)).toEqual(["valid", "expired"]);
    expect(s2.branches![0]!.nodes.map((n) => [n.kind, n.id, n.n])).toEqual([["step", "s3", 3], ["step", "s5", 4]]);
    expect(s2.branches![1]!.nodes.map((n) => [n.kind, n.id, n.n])).toEqual([["step", "s4", 5], ["ref", "s5", 4]]);
    const s4 = s2.branches![1]!.nodes[0]!;
    expect(s4.kind === "step" && s4.unverified && s4.where === "error.ts").toBe(true);
  });

  test("view caption and saved list", () => {
    const v = traceView(tr, "s3", ["s1", "s2", "s3"], fmt);
    expect(v.caption).toBe("3 steps seen \u00b7 1 branch point");
    expect(v.canBack).toBe(true);
    expect(traceItems([{ id: "t", title: "T", createdAt: "", source: "agent", steps: 10, branches: 3, unverified: 2 }], fmt)[0])
      .toEqual({ id: "t", title: "T", caption: "10 steps \u00b7 3 branch points", warning: "2 not verified" });
  });

  test("card offers the branches, then next, then the end", () => {
    const branch = traceCardMarkdown(tr, "s2", fmt);
    expect(branch).toContain("Step 2 of 5");
    expect(branch).toContain("branch point");
    expect(branch).toContain(`- **valid** &nbsp; [$(arrow-right) 3 \u00b7 \`discount\`](${commandUri("vergil.traceStep", "s3")})\n- **expired** `);
    expect(branch).toContain(`\`error\`](${commandUri("vergil.traceStep", "s4")})`);
    expect(traceCardMarkdown(tr, "s1", fmt)).toContain(commandUri("vergil.traceStep", "s2"));
    expect(traceCardMarkdown(tr, "s4", fmt)).toContain("Not verified");
    expect(traceCardMarkdown(tr, "s5", fmt)).toContain(commandUri("vergil.exportTrace"));
  });

  test("the command for a new flow quotes what the user typed", () => {
    expect(traceCommand('  save  an "order" ')).toBe("/vergil:trace \"save an 'order'\"");
  });
});

describe("step mode", () => {
  const all = [ann("ann_10", "old"), ann("ann_21", "new", "approved"), ann("ann_22", "new", "changes"), ann("ann_23", "new"), ann("ann_24", "new", "read")];
  const sessions = groupSessions(all);

  test("waits on the open changes of the current request only", () => {
    expect(awaiting(sessions).map((a) => a.id)).toEqual(["ann_23", "ann_24"]);
    expect(stepView(true, sessions, undefined, fmt)).toEqual({ on: true, waiting: { id: "ann_23", symbol: "A.f" } });
    expect(stepView(true, sessions, "ann_24", fmt).waiting?.id).toBe("ann_24");
    expect(stepView(false, sessions, undefined, fmt)).toEqual({ on: false });
    expect(stepView(true, [], undefined, fmt).waiting).toBeUndefined();
  });

  test("the card asks for an answer, and shows the correction", () => {
    const opts = { state: "aligned" as const, range: { startLine: 1, endLine: 2 } };
    const card = explanationMarkdown(all[3]!, { ...opts, step: true });
    expect(card).toContain(commandUri("vergil.requestChanges", "ann_23"));
    expect(card).toContain("Approve and continue");
    expect(explanationMarkdown(all[3]!, opts)).not.toContain("vergil.requestChanges");
    expect(explanationMarkdown({ ...all[2]!, feedback: "rename it" }, opts)).toContain("rename it");
    expect(itemState(all[2]!, undefined, true)).toBe("changes");
  });
});

describe("quiz", () => {
  const q = (chosen?: number) => ({ question: "Q?", choices: ["a", "b", "c"], answer: 1, explanation: "Because.", lines: [1, 1] as [number, number], chosen, model: "m", at: "", contentHash: "h" });

  test("shows the open question, else asks for a new one", () => {
    expect(currentQuiz([q(0), q()], false)?.chosen).toBeUndefined();
    expect(currentQuiz([q()], true)).toBeUndefined();
    expect(currentQuiz([q(1)], false)).toBeUndefined();
    expect(currentQuiz(undefined, false)).toBeUndefined();
  });

  test("hides the answer until the user picks one", () => {
    const a = { ...ann("ann_1", "s"), quizzes: [q(1), q()] };
    const open = quizView(a, { index: 1, loading: false }, false, fmt);
    expect(open.answer).toBeUndefined();
    expect(open.explanation).toBeUndefined();
    expect(open.caption).toBe("Question 2 \u00b7 1 of 1 answered right");
    const done = quizView({ ...a, quizzes: [q(1), q(2)] }, { index: 1, loading: false }, true, fmt);
    expect([done.answer, done.chosen, done.explanation, done.stale]).toEqual([1, 2, "Because.", true]);
    expect(explanationMarkdown(a, { state: "aligned", range: { startLine: 1, endLine: 2 }, quiz: true })).toContain(commandUri("vergil.quiz", "ann_1"));
    // Off by default: the card offers it only when the setting is on.
    expect(explanationMarkdown(a, { state: "aligned", range: { startLine: 1, endLine: 2 } })).not.toContain(commandUri("vergil.quiz", "ann_1"));
  });
});

describe("export and sharing", () => {
  test("a request as Markdown, by file", () => {
    const a = (id: string, file: string, symbol: string, kind: Annotation["kind"], why: string) =>
      ({ ...ann(id, "s", id === "ann_11" ? "approved" : "pending"), summary: id === "ann_11" ? "Does x." : undefined, kind, why, anchor: { file, symbol, range: { startLine: 3, endLine: 9 } } }) as Annotation;
    const [s] = groupSessions([a("ann_11", "src/a.ts", "A.f", "added", "Needed\nfor X."), { ...a("ann_12", "src/b.ts", "", "modified", ""), skipped: "trivial" }, a("ann_13", "src/a.ts", "old", "removed", "Unused.")],
      [{ id: "s", sessionId: "s", text: "Add X", timestamp: "" }]);
    const md = requestMarkdown(s!, (x) => x.anchor.range, fmt);
    expect(md).toBe(
      "## Add X\n\n3 changes in 2 files \u00b7 1 approved\n\n### `src/a.ts`\n\n- **`A.f`** (added \u00b7 lines 3-9): Needed for X.\n  What it does: Does x.\n- **`old`** (removed): Unused.\n\n" +
        "### `src/b.ts`\n\n- **(top level)** (modified \u00b7 lines 3-9) \u2014 _Obvious change (import, comment or spacing): no explanation asked._\n",
    );
  });

  test("switches .gitignore between local and shared, keeping the rest", () => {
    const local = "node_modules/\n# Vergil explanations (local; remove to share them with your team)\n.vergil/\n";
    expect(vergilSharing(local)).toBe("local");
    expect(vergilSharing("node_modules/\n")).toBe("none");
    expect(vergilSharing(undefined)).toBe("none");
    const shared = withVergilSharing(local, true);
    expect(vergilSharing(shared)).toBe("shared");
    expect(shared).toStartWith("node_modules/\n\n# Vergil: explanations");
    expect(shared).toContain(".vergil/*\n!.vergil/annotations/\n!.vergil/traces/\n!.vergil/config.json\n");
    expect(shared).not.toContain("prompts");
    expect(withVergilSharing(shared, false)).toBe("node_modules/\n\n# Vergil explanations (local; remove to share them with your team)\n.vergil/\n");
    expect(withVergilSharing(undefined, true)).toStartWith("# Vergil:");
  });
});

describe("overview", () => {
  test("lists the parts in reading order, with the state of explained ones", () => {
    const data = {
      kind: "request" as const, title: "Add a fee", summary: "Adds a fee.", model: "claude:haiku", cached: true,
      items: [
        { symbol: "Service.total", file: "src/service.ts", line: 4, role: "Adds it.", annotationId: "ann_2" },
        { symbol: "old", file: "src/a.ts", line: 0, role: "", annotationId: "ann_9", kind: "removed" as const },
        { symbol: "helper", file: "src/a.ts", line: 9, role: "Helps." },
      ],
    };
    const v = overviewView({ kind: "request", title: "fallback", loading: false, data }, (id) => (id === "ann_2" ? "approved" : undefined), fmt);
    expect(v.label).toBe("Overview of the request");
    expect(v.title).toBe("Add a fee");
    expect(v.caption).toBe("claude:haiku \u00b7 saved");
    expect(v.items.map((i) => i.where)).toEqual(["service.ts:4", "a.ts \u00b7 Removed", "a.ts:9"]);
    expect(v.items[0]).toMatchObject({ index: 0, role: "Adds it.", state: "approved" });
    expect(v.items[1]!.role).toBeUndefined();
    const loading = overviewView({ kind: "class", title: "src/a.ts", loading: true }, () => undefined, fmt);
    expect(loading).toMatchObject({ label: "Overview of the type", title: "src/a.ts", loading: true, items: [] });
  });
});

test("the skipped note says when the summary was written on request", () => {
  const a = { id: "a", kind: "added", status: "pending", skipped: "ignored", anchor: { file: "a.ts", symbol: "f", range: { startLine: 1, endLine: 2 } } } as unknown as Annotation;
  expect(skippedNote(a, (s: string) => s)).toBe("The agent did not explain this change.");
  expect(skippedNote({ ...a, summary: "Seeds the repository." }, (s: string) => s)).toBe("The agent did not explain this change. The summary was written on request.");
  expect(skippedNote({ ...a, why: "because" }, (s: string) => s)).toBeUndefined();
});
