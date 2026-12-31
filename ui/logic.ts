// UI-independent logic, unit-tested with `bun test`. Every user-visible
// string goes through a `T` function: vscode.l10n.t in the extension, `fmt`
// (English, no translation) in tests.
import type { History, Annotation, AnchorState, Quiz, DetailCheck, Kind, Overview, Prompt, QA, Related, Trace, TraceNext, TraceSummary, Resolved, SetupAgent, SetupSetting, SetupStatus, Tag } from "./types";

/** Translates a message and fills {0}, {1}... placeholders. */
export type T = (message: string, ...args: Array<string | number | boolean>) => string;

export const fmt: T = (message, ...args) => message.replace(/\{(\d+)\}/g, (m, i: string) => String(args[Number(i)] ?? m));

/** A group of changes: one user request (or one session, for older data). */
export interface Session {
  id: string;
  title: string; // the user's request, "" when unknown
  annotations: Annotation[]; // oldest first
  startedAt: string;
}

/** Groups annotations by user request (else by session), newest first. */
export function groupSessions(all: Annotation[], prompts: Prompt[] = []): Session[] {
  const titles = new Map(prompts.map((p) => [p.id, p.text]));
  const byId = new Map<string, Annotation[]>();
  for (const a of all) {
    const key = a.promptId || a.sessionId || "";
    const list = byId.get(key) ?? [];
    list.push(a);
    byId.set(key, list);
  }
  const sessions: Session[] = [];
  for (const [id, list] of byId) {
    list.sort((x, y) => x.id.localeCompare(y.id));
    sessions.push({ id, title: firstLine(titles.get(id) ?? ""), annotations: list, startedAt: list[0]?.createdAt ?? "" });
  }
  return sessions.sort((x, y) => y.startedAt.localeCompare(x.startedAt));
}

function firstLine(text: string): string {
  const line = text.trim().split("\n")[0] ?? "";
  return line.length > 120 ? line.slice(0, 119) + "\u2026" : line;
}

export function progress(s: Session): { approved: number; total: number } {
  return { approved: s.annotations.filter((a) => a.status === "approved").length, total: s.annotations.length };
}

const rank = { high: 0, normal: 1, low: 2 };

/** The changes of a request as the sidebar lists them: those to verify first, the obvious ones last. */
export function readingOrder(s: Session | undefined): Annotation[] {
  return [...(s?.annotations ?? [])].sort((a, b) => rank[a.priority ?? "normal"] - rank[b.priority ?? "normal"]); // stable
}

/** What "Approve all" of a request (or of its obvious changes) covers; a requested correction stays open. */
export function bulkApproval(s: Session, obvious: boolean): { ids: string[]; unopened: Annotation[] } {
  const open = readingOrder(s).filter((a) => (a.status === "pending" || a.status === "read") && (!obvious || a.priority === "low"));
  return { ids: open.map((a) => a.id), unopened: open.filter((a) => a.status === "pending" && !!a.tags?.length) };
}

export function tagLabel(tag: Tag, t: T): string {
  return (
    {
      assumption: t("assumption"),
      "edge-case": t("edge case"),
      security: t("security"),
      "behavior-change": t("changes behavior"),
      tradeoff: t("debatable choice"),
      incomplete: t("incomplete"),
    } as Record<string, string>
  )[tag] ?? tag;
}

/**
 * Next annotation to look at after `currentId` in the same group: the first
 * not-approved one after it, wrapping around. Without a current one, the first
 * not-approved annotation of the newest group.
 */
export function nextAnnotation(sessions: Session[], currentId?: string): Annotation | undefined {
  const session = (currentId && sessions.find((s) => s.annotations.some((a) => a.id === currentId))) || sessions[0];
  if (!session) return undefined;
  const list = readingOrder(session);
  const start = currentId ? list.findIndex((a) => a.id === currentId) + 1 : 0;
  for (let i = 0; i < list.length; i++) {
    const a = list[(start + i) % list.length]!;
    if (a.status !== "approved" && a.id !== currentId) return a;
  }
  return undefined;
}

/** The annotation before `currentId` in its group (wrapping), whatever its status. */
export function previousAnnotation(sessions: Session[], currentId?: string): Annotation | undefined {
  const session = (currentId && sessions.find((s) => s.annotations.some((a) => a.id === currentId))) || sessions[0];
  const list = readingOrder(session);
  if (list.length === 0) return undefined;
  const i = currentId ? list.findIndex((a) => a.id === currentId) : 0;
  return list[(i - 1 + list.length) % list.length];
}

export function positionInSession(sessions: Session[], id: string): { index: number; total: number } | undefined {
  for (const s of sessions) {
    const i = readingOrder(s).findIndex((a) => a.id === id);
    if (i >= 0) return { index: i + 1, total: s.annotations.length };
  }
  return undefined;
}

export function kindLabel(kind: Kind, t: T): string {
  return { added: t("Added"), modified: t("Modified"), removed: t("Removed") }[kind];
}

/** Badge colours of the mockup: text and surface per kind. */
const kindColors: Record<Kind, [string, string]> = {
  added: ["#E8B04B", "#2a2618"],
  modified: ["#4daafc", "#1b2a3a"],
  removed: ["#f48771", "#3a2220"],
};

/** Text and surface per tag; the sidebar's are in sidebar.css. */
const tagColors: Record<Tag, [string, string]> = {
  security: ["#f48771", "#3a2220"],
  "behavior-change": ["#d7a0f5", "#30223a"],
  assumption: ["#E8B04B", "#2a2618"],
  "edge-case": ["#4daafc", "#1b2a3a"],
  tradeoff: ["#5cc8b8", "#1a302d"],
  incomplete: ["#b8b8b8", "#2f2f2f"],
};

/** Encodes arguments for a `command:` link in trusted markdown. */
export function commandUri(command: string, ...args: unknown[]): string {
  return `command:${command}?${encodeURIComponent(JSON.stringify(args))}`;
}

export function escapeMd(text: string): string {
  return text.replace(/[\\`*_{}[\]()#+\-.!|<>]/g, "\\$&");
}

function code(text: string): string {
  return "`" + text.replace(/`/g, "'") + "`";
}

function label(text: string): string {
  return `<span style="color:#9d9d9d;">${text.toUpperCase()}</span>`;
}

/** Markdown body of the explanation card (a comment thread), laid out as in the mockup. */
export function explanationMarkdown(
  a: Annotation,
  opts: {
    state: AnchorState;
    range: { startLine: number; endLine: number };
    position?: { index: number; total: number };
    detailStale?: boolean;
    /** Computed by the backend; replaces the stored ones. */
    related?: Related[];
    /** Step mode: the agent may be waiting for an answer about this change. */
    step?: boolean;
    /** "Quiz me" is offered (setting vergil.quiz). */
    quiz?: boolean;
    t?: T;
  },
): string {
  const t = opts.t ?? fmt;
  const [fg, bg] = kindColors[a.kind];
  const badge = `<span style="color:${fg};background-color:${bg};">&nbsp;${kindLabel(a.kind, t)}&nbsp;</span>`;
  const where = t("lines {0}-{1}", opts.range.startLine, opts.range.endLine);
  const pos = opts.position ? ` \u00b7 ${t("Change {0} of {1}", opts.position.index, opts.position.total)}` : "";
  const parts: string[] = [`${badge} ${code(a.anchor.symbol ?? a.anchor.file)} \u00b7 ${where}${pos}`];
  if (opts.state === "changed") parts.push(`$(warning) ${t("The code changed after this explanation; it may no longer be accurate.")}`);
  if (opts.state === "lost") parts.push(`$(warning) ${t("The explained code can no longer be found in this file.")}`);
  if (a.summary) {
    parts.push(`### ${escapeMd(a.summary)}`);
    if (opts.detailStale) {
      parts.push(`$(warning) ${t("The code changed after the detailed explanation.")} [${t("Regenerate")}](${commandUri("vergil.detail", a.id)})`);
    }
  }
  if (a.tags?.length) {
    const tags = a.tags.map((x) => `<span style="color:${tagColors[x]?.[0] ?? "#9d9d9d"};background-color:${tagColors[x]?.[1] ?? "#2a2a2a"};">&nbsp;${tagLabel(x, t)}&nbsp;</span>`);
    parts.push(`${tags.join(" ")} &nbsp; $(eye) **${escapeMd(a.check ?? "")}**`);
  }
  if (a.why) parts.push(`${label(t("Why"))} &nbsp; ${escapeMd(a.why)}`);
  else if (skippedNote(a, t)) parts.push(`$(info) ${escapeMd(skippedNote(a, t)!)}`);
  if (a.status === "changes" && a.feedback) parts.push(`${label(t("Correction requested"))} &nbsp; ${escapeMd(a.feedback)}`);
  const related = opts.related ?? a.related;
  if (related?.length) {
    const relation = (r: string) => ({ calls: t("calls"), "called-by": t("called by"), uses: t("uses") })[r] ?? r;
    const links = related.map((r) => {
      const loc = r.file ? ` ${escapeMd(r.file.split("/").pop() ?? r.file)}${r.line ? `:${r.line}` : ""}` : "";
      const go = `[${escapeMd(relation(r.relation))} ${code(r.symbol)}${loc}](${commandUri("vergil.goToSymbol", r.symbol, r.file ?? "", r.line ?? 0)})`;
      const explain = r.file && r.line ? ` [$(sparkle)](${commandUri("vergil.explainAt", r.file, r.line)} "${t("Explain")}")` : "";
      return go + explain;
    });
    parts.push(`${label(t("Related"))} &nbsp; ${links.join(" \u00b7 ")}`);
  }
  const lines =
    a.kind === "removed"
      ? []
      : [
          `[$(list-ordered) ${t("Line by line")}](${commandUri("vergil.lines", a.id)})`,
          ...(!opts.quiz ? [] : [`[$(mortar-board) ${t("Quiz me")}](${commandUri("vergil.quiz", a.id)})`]),
        ];
  const approve =
    a.status === "approved"
      ? [`$(pass-filled) ${t("Approved")}`, `[${t("Undo")}](${commandUri("vergil.unapprove", a.id)})`]
      : opts.step
        ? [
            `[$(pass) ${t("Approve and continue")}](${commandUri("vergil.approve", a.id)})`,
            `[$(comment) ${t("Ask for a correction")}](${commandUri("vergil.requestChanges", a.id)})`,
          ]
        : [`[$(circle-large-outline) ${t("I have read it, approve")}](${commandUri("vergil.approve", a.id)})`];
  const next = `[${t("Next")} $(arrow-right)](${commandUri("vergil.next", a.id)})`;
  parts.push("---", [...lines, ...approve, next].join(" &nbsp;\u00b7&nbsp; "));
  return parts.join("\n\n");
}

/** Settings passed to the backend as environment variables (empty ones are left out). */
export function settingsEnv(get: (key: string) => string | undefined): Record<string, string> {
  const map: Record<string, string> = {
    language: "VERGIL_LANGUAGE",
    "detail.provider": "VERGIL_DETAIL_PROVIDER",
    "detail.model": "VERGIL_DETAIL_MODEL",
    "detail.baseUrl": "VERGIL_DETAIL_BASE_URL",
    "detail.apiKeyEnv": "VERGIL_DETAIL_API_KEY_ENV",
  };
  const env: Record<string, string> = {};
  for (const [key, name] of Object.entries(map)) {
    const v = get(key)?.trim();
    if (v) env[name] = v;
  }
  return env;
}

// ---- sidebar ----------------------------------------------------------------
// The sidebar webview renders this state; it holds no logic of its own.

/** Explanation states of the mockup. */
export type ItemState = "approved" | "toRead" | "waiting" | "stale" | "changes";

export interface SidebarItem {
  id: string;
  symbol: string;
  file: string;
  kind: Kind;
  state: ItemState;
  stateLabel: string;
  current: boolean;
  tags: { id: Tag; label: string }[];
  check?: string;
  /** Why it is listed first without a tag: removed code, or a large change. */
  reason?: string;
}

/** Which changes the sidebar lists. */
export type Filter = "all" | "toRead" | "toVerify" | "stale";

export function matches(a: Annotation, r: Resolved | undefined, filter: Filter): boolean {
  switch (filter) {
    case "toRead":
      return a.status !== "approved";
    case "toVerify":
      return a.status !== "approved" && !!a.tags?.length;
    case "stale":
      return !!r && r.state !== "aligned";
  }
  return true;
}

/** The filters with how many changes they list. Alignment is known for every file only while its filter is on. */
export function filterView(sessions: Session[], resolved: (a: Annotation) => Resolved | undefined, active: Filter, t: T): { id: Filter; label: string; active: boolean }[] {
  const all = sessions.flatMap((s) => s.annotations);
  const count = (f: Filter) => all.filter((a) => matches(a, resolved(a), f)).length;
  const label = (f: Filter, name: string) => ({ id: f, label: f === "all" || (f === "stale" && active !== "stale") ? name : `${name} ${count(f)}`, active: f === active });
  return [label("all", t("All")), label("toRead", t("To read")), label("toVerify", t("To verify")), label("stale", t("Not aligned"))];
}

export interface SidebarGroup {
  id: string;
  title: string;
  caption: string; // "1 of 5 changes approved"
  approved: number;
  total: number;
  items: SidebarItem[];
  /** Low priority changes, folded; none while a filter is on. */
  obvious?: { label: string; open: boolean; canApprove: boolean; items: SidebarItem[] };
  /** Something is left to approve. */
  canApprove: boolean;
}

export interface LineStep {
  label: string; // ":44" or ":48-50"
  text: string;
  range: [number, number]; // file lines, now
  qa: { question: string; answer: string }[];
}

export interface LinesView {
  id: string; // annotation id, or "code:<file>:<line>" for any function
  symbol: string;
  summary?: string;
  steps: LineStep[];
  index: number;
  loading: boolean;
  error?: string;
  stale: boolean;
  asking?: boolean;
  askError?: string;
}

/** Messages from the sidebar webview to the extension. */
export type WebviewMessage =
  | { type: "ready" }
  | { type: "reveal"; id: string }
  | { type: "approve"; id: string }
  | { type: "approveAll"; id: string; obvious: boolean }
  | { type: "filter"; filter: Filter }
  | { type: "lines"; id: string }
  | { type: "step"; index: number }
  | { type: "ask"; question: string }
  | { type: "list" }
  | { type: "regenerate"; id: string }
  | { type: "connect"; agent?: "claude" | "codex" }
  | { type: "openTrace"; id: string }
  | { type: "deleteTrace"; id: string }
  | { type: "traceStep"; id: string }
  | { type: "traceBack" }
  | { type: "exportTrace" }
  | { type: "importTour" }
  | { type: "newTrace" }
  | { type: "exportRequest"; id: string }
  | { type: "removeExplanation"; id: string }
  | { type: "removeRequest"; id: string }
  | { type: "overview"; id: string }
  | { type: "historyItem"; id: string }
  | { type: "historyExplain" }
  | { type: "overviewItem"; index: number }
  | { type: "overviewRegenerate" }
  | { type: "setQuiz"; on: boolean }
  | { type: "whysToAgent"; on: boolean }
  | { type: "sharing"; shared: boolean }
  | { type: "quiz"; id: string }
  | { type: "quizAnswer"; choice: number }
  | { type: "quizAnother" }
  | { type: "stepMode"; on: boolean }
  | { type: "explanations" }
  | { type: "requestChanges"; id: string }
  | { type: "allowCodex" }
  | { type: "updatePlugin"; agent: "claude" | "codex" }
  | { type: "testDetail" }
  | { type: "openSettings" }
  | { type: "openConfig"; scope: "user" | "project" };

/** The chain of one agent, from the plugin to the first explanation. */
export interface Checklist {
  agent: string;
  items: { label: string; state: "ok" | "wait" | "fail" }[];
  /** What to do next, or why the chain stops. */
  hint?: string;
  problem: boolean;
  action?: { label: string; message: WebviewMessage };
}

export interface SetupRow {
  /** Shown until the chain is complete, or when it breaks. */
  checklist?: Checklist;
  label: string;
  value: string;
  note?: string; // source, version...
  state?: "ok" | "warn" | "off";
  action?: { label: string; message: WebviewMessage };
}

export interface SetupView {
  open: boolean; // expanded: something needs attention
  agents: SetupRow[];
  settings: SetupRow[];
  test?: { state: "running" | "ok" | "error"; text: string };
  error?: string;
  devPlugin?: string; // development: the plugin is loaded with --plugin-dir
}

/** A saved flow in the list. */
export interface TraceItem {
  id: string;
  title: string;
  caption: string; // "10 steps, 3 branch points"
  warning?: string; // "2 not verified"
}

/** A node of the flow map: a step, or a link back to a step already shown. */
export type MapNode =
  | { kind: "step"; id: string; n: number; symbol: string; where: string; state: "current" | "visited" | "plain"; unverified: boolean; branches?: MapBranch[] }
  | { kind: "ref"; id: string; n: number; symbol: string };

export interface MapBranch {
  condition: string;
  nodes: MapNode[];
}

export interface TraceView {
  title: string;
  query?: string;
  map: MapNode[];
  caption: string; // "4 steps seen, 1 branch point"
  canBack: boolean;
}

/** Step mode: the switch, and the change the agent is waiting on. */
export interface StepView {
  on: boolean;
  waiting?: { id: string; symbol: string };
}

/** The changes of the current request that still need an answer, oldest first. */
export function awaiting(sessions: Session[]): Annotation[] {
  return (sessions[0]?.annotations ?? []).filter((a) => a.status === "pending" || a.status === "read");
}

export function stepView(on: boolean, sessions: Session[], currentId: string | undefined, t: T): StepView {
  if (!on) return { on };
  const open = awaiting(sessions);
  const a = open.find((x) => x.id === currentId) ?? open[0];
  return { on, waiting: a && { id: a.id, symbol: a.anchor.symbol || a.anchor.file.split("/").pop() || t("(top level)") } };
}

/** The quiz mode of the sidebar: one question at a time. */
export interface QuizView {
  id: string;
  symbol: string;
  loading: boolean;
  error?: string;
  question?: string;
  choices: string[];
  chosen?: number;
  answer?: number; // shown once answered
  explanation?: string;
  stale: boolean; // the code changed after the question was written
  caption: string; // "Question 2 \u00b7 1 right so far"
}

/**
 * The question to show: the newest, unless it is answered or about older
 * code, in which case a new one is needed (undefined).
 */
export function currentQuiz(quizzes: Quiz[] | undefined, stale: boolean): Quiz | undefined {
  const q = quizzes?.[quizzes.length - 1];
  return q && q.chosen === undefined && !stale ? q : undefined;
}

export function quizView(
  a: Annotation,
  m: { index?: number; loading: boolean; error?: string },
  stale: boolean,
  t: T,
): QuizView {
  const all = a.quizzes ?? [];
  const q = m.index !== undefined ? all[m.index] : undefined;
  const answered = all.filter((x) => x.chosen !== undefined);
  const right = answered.filter((x) => x.chosen === x.answer).length;
  const done = q?.chosen !== undefined;
  return {
    id: a.id,
    symbol: a.anchor.symbol || a.anchor.file,
    loading: m.loading,
    error: m.error,
    question: q?.question,
    choices: q?.choices ?? [],
    chosen: q?.chosen,
    answer: done ? q!.answer : undefined,
    explanation: done ? q!.explanation : undefined,
    stale: !!q && stale && m.index === all.length - 1,
    caption: q
      ? answered.length
        ? t("Question {0} \u00b7 {1} of {2} answered right", (m.index ?? 0) + 1, right, answered.length)
        : t("Question {0}", (m.index ?? 0) + 1)
      : "",
  };
}

export interface OverviewView {
  label: string; // "Overview of the request", "Overview of the file"...
  title: string;
  loading: boolean;
  error?: string;
  summary?: string;
  items: { index: number; symbol: string; where: string; role?: string; state?: ItemState }[];
  caption?: string; // model, cached
}

/** The overview mode of the sidebar. */
export function overviewView(
  m: { kind: Overview["kind"]; title: string; loading: boolean; error?: string; data?: Overview },
  stateOf: (annotationId: string) => ItemState | undefined,
  t: T,
): OverviewView {
  const label = { request: t("Overview of the request"), file: t("Overview of the file"), class: t("Overview of the type") }[m.kind];
  const d = m.data;
  return {
    label,
    title: d?.title || m.title,
    loading: m.loading,
    error: m.error,
    summary: d?.summary,
    items: (d?.items ?? []).map((it, index) => ({
      index,
      symbol: it.symbol,
      where: it.line > 0 ? `${it.file.split("/").pop()}:${it.line}` : `${it.file.split("/").pop()} \u00b7 ${t("Removed")}`,
      role: it.role || undefined,
      state: it.annotationId ? stateOf(it.annotationId) : undefined,
    })),
    caption: d ? (d.cached ? t("{0} \u00b7 saved", d.model) : d.model) : undefined,
  };
}

/** "Why is this here?": the saved whys of the code at a line, newest first. */
export interface HistoryView {
  title: string;
  where: string; // "order.ts:12"
  loading: boolean;
  error?: string;
  caption?: string; // "3 explanations"
  items: {
    id: string;
    date: string;
    /** Set when it differs from the title: the enclosing type, a former name. */
    symbol?: string;
    kind: string;
    request?: string;
    why?: string;
    note?: string; // no why: the reason
    tags: { id: Tag; label: string }[];
    check?: string;
    approval: string;
    approved: boolean;
    changed?: string; // the code is no longer the one explained
  }[];
}

/** `live` gives the explanation as it is now, undefined once removed. */
export function historyView(
  m: { file: string; line: number; loading: boolean; error?: string; data?: History },
  live: (id: string) => Annotation | undefined,
  t: T,
): HistoryView {
  const file = m.file.split("/").pop() ?? m.file;
  const title = m.data?.symbol || file;
  const last = (s: string) => s.split(/[.:#]/).pop();
  const day = (s: string) => new Date(s).toLocaleDateString();
  const items = (m.data?.entries ?? []).flatMap((e) => {
    const a = live(e.annotation.id);
    if (!a) return [];
    const approved = a.status === "approved";
    const when = a.approvedAt ? day(a.approvedAt) : "";
    return [{
      id: a.id,
      date: day(a.createdAt),
      symbol: a.anchor.symbol && last(a.anchor.symbol) !== last(title) ? a.anchor.symbol : undefined,
      kind: kindLabel(a.kind, t),
      request: e.request,
      why: a.why || undefined,
      note: a.why ? undefined : (skippedNote(a, t) ?? a.summary),
      tags: (a.tags ?? []).map((id) => ({ id, label: tagLabel(id, t) })),
      check: a.check,
      approved,
      approval: !approved ? t("not approved") : a.approvedBy && when ? t("approved by {0} on {1}", a.approvedBy, when) : when ? t("approved on {0}", when) : t("approved"),
      changed: e.state === "aligned" ? undefined : t("the code changed since"),
    }];
  });
  return {
    title,
    where: `${file}:${m.line}`,
    loading: m.loading,
    error: m.error,
    caption: items.length > 1 ? t("{0} explanations, newest first", items.length) : undefined,
    items,
  };
}

export interface SidebarState {
  history?: HistoryView;
  step?: StepView;
  overview?: OverviewView;
  setup?: SetupView;
  traces?: TraceItem[];
  trace?: TraceView;
  mode: "list" | "lines" | "trace" | "quiz" | "overview" | "history";
  /** An agent has the Vergil plugin: the empty list does not offer to connect one. */
  connected?: boolean;
  /** Shown by the empty list: how far each connected agent got. */
  checklists?: Checklist[];
  quiz?: QuizView;
  current?: SidebarGroup;
  earlier: SidebarGroup[];
  filters?: { id: Filter; label: string; active: boolean }[];
  lines?: LinesView;
  strings: Record<string, string>;
}

export function itemState(a: Annotation, r: Resolved | undefined, current: boolean): ItemState {
  if (a.status === "changes") return "changes";
  if (r && r.state !== "aligned") return "stale";
  if (a.status === "approved") return "approved";
  return current || a.status === "read" ? "toRead" : "waiting";
}

export function sidebarGroups(
  sessions: Session[],
  resolved: (a: Annotation) => Resolved | undefined,
  currentId: string | undefined,
  t: T,
  filter: Filter = "all",
): SidebarGroup[] {
  const labels: Record<ItemState, string> = {
    approved: t("approved"),
    toRead: t("to read"),
    waiting: t("waiting"),
    stale: t("not aligned"),
    changes: t("correction requested"),
  };
  const item = (a: Annotation): SidebarItem => {
    const current = a.id === currentId;
    const state = itemState(a, resolved(a), current);
    const file = a.anchor.file.split("/").pop() ?? a.anchor.file;
    const tags = (a.tags ?? []).map((id) => ({ id, label: tagLabel(id, t) }));
    const reason = a.priority !== "high" || tags.length ? undefined : a.kind === "removed" ? t("removed code") : t("large change");
    return { id: a.id, symbol: a.anchor.symbol || t("(top level)"), file, kind: a.kind, state, stateLabel: labels[state], current, tags, check: a.check, reason };
  };
  return sessions.flatMap((s, i) => {
    const p = progress(s);
    const shown = readingOrder(s).filter((a) => matches(a, resolved(a), filter));
    if (i > 0 && shown.length === 0) return [];
    const low = filter === "all" ? shown.filter((a) => a.priority === "low") : [];
    const date = s.startedAt ? new Date(s.startedAt).toLocaleString() : "";
    return [{
      id: s.id,
      title: s.title || t("Changes of {0}", date),
      caption: t("{0} of {1} changes approved", p.approved, p.total),
      approved: p.approved,
      total: p.total,
      items: shown.filter((a) => !low.includes(a)).map(item),
      obvious: low.length
        ? {
            label: low.length === 1 ? t("1 obvious change") : t("{0} obvious changes", low.length),
            open: low.some((a) => a.id === currentId),
            canApprove: bulkApproval(s, true).ids.length > 0,
            items: low.map(item),
          }
        : undefined,
      canApprove: bulkApproval(s, false).ids.length > 0,
    }];
  });
}

/**
 * The line-by-line steps of an annotation (or of any explained code), at the
 * block's current lines, each with the questions asked about its lines.
 */
export function lineSteps(a: { lineByLine?: Annotation["lineByLine"]; qa?: QA[] }, blockStart: number): LineStep[] {
  return (a.lineByLine ?? []).map(({ lines: [s, e], text }) => {
    const from = blockStart + s - 1;
    const to = blockStart + e - 1;
    const qa = (a.qa ?? []).filter((q) => q.lines[0] <= e && s <= q.lines[1]).map((q) => ({ question: q.question, answer: q.answer }));
    return { label: from === to ? `:${from}` : `:${from}-${to}`, text, range: [from, to], qa };
  });
}

/** Strings the webview shows, translated by the extension. */
export function sidebarStrings(t: T): Record<string, string> {
  return {
    currentRequest: t("Current request"),
    earlier: t("Earlier requests"),
    empty: t('No explanations yet. Start Claude Code in this folder with the Vergil plugin and the "vergil:guided" output style, then ask for a change.'),
    emptyConnected: t("No explanations yet. Ask the agent for a change: Vergil explains it here."),
    emptyList: t("No explanations yet."),
    lineByLine: t("Line by line"),
    backToList: t("Back to the list"),
    step: t("Step {0} of {1}"),
    back: t("Back"),
    next: t("Next step"),
    loading: t("Writing the line-by-line explanation..."),
    retry: t("Try again"),
    stale: t("The code changed after this explanation."),
    regenerate: t("Regenerate"),
    approve: t("Approve"),
    approveAll: t("Approve all"),
    nothingHere: t("Nothing here."),
    filter: t("Filter"),
    noSteps: t("The detail model gave no line notes for this block."),
    connect: t("Connect an agent"),
    flows: t("Saved flows"),
    flow: t("Flow"),
    exportTour: t("Export to CodeTour"),
    exportRequest: t("Export to Markdown"),
    remove: t("Remove"),
    removeExplanation: t("Remove the explanation"),
    overview: t("Overview"),
    overviewLoading: t("Reading the code to explain how it fits together..."),
    readingOrder: t("Reading order"),
    history: t("Why is this here?"),
    historyEmpty: t("No saved explanation for this code: it was written before Vergil, by hand, or renamed since."),
    historyExplain: t("Explain this code"),
    importTour: t("Import from CodeTour"),
    newFlow: t("New flow"),
    quiz: t("Quiz me"),
    quizLoading: t("Writing a question about this code..."),
    quizRight: t("Right."),
    quizWrong: t("Not quite."),
    quizAnother: t("Another question"),
    quizStale: t("The code changed after this question."),
    quizHint: t("Optional: it does not affect approval."),
    stepMode: t("Step mode"),
    stepOff: t("Turn it on to have the agent stop after each change until you approve it."),
    stepOn: t("The agent stops after each change until you approve it."),
    stepWaiting: t("Waiting for your answer:"),
    approveGo: t("Approve and continue"),
    requestChanges: t("Ask for a correction"),
    delete: t("Delete"),
    flowHint: t('Ask your agent: /vergil:trace "checkout of an order"'),
    notVerified: t("not verified"),
    askLabel: t("Question about this line"),
    askPlaceholder: t("e.g. why Math.min and not an if?"),
    ask: t("Ask"),
    asking: t("Thinking..."),
    setup: t("Setup"),
    agents: t("Agents"),
    settings: t("Settings"),
    openSettings: t("Open settings"),
    userFile: t("User config file"),
    projectFile: t("Project config file"),
  };
}

// ---- connect an agent -----------------------------------------------------

export const MARKETPLACE = "Type-Here/vergil";

/** Parses "2.1.353 (Claude Code)" into [2, 1, 353]. */
export function parseVersion(text: string): number[] | undefined {
  const m = /(\d+)\.(\d+)\.(\d+)/.exec(text);
  return m ? [Number(m[1]), Number(m[2]), Number(m[3])] : undefined;
}

function atLeast(v: number[], min: number[]): boolean {
  for (let i = 0; i < min.length; i++) {
    if ((v[i] ?? 0) !== min[i]) return (v[i] ?? 0) > min[i]!;
  }
  return true;
}

/**
 * Shell command that installs the Vergil plugin for Claude Code. Recent
 * versions do it in one step; older ones add the marketplace first (";" so
 * that an already added marketplace does not stop the install).
 */
export function claudeInstallCommand(version: number[] | undefined): string {
  if (version && atLeast(version, [2, 1, 292])) return `claude plugin install vergil --marketplace ${MARKETPLACE}`;
  return `claude plugin marketplace add ${MARKETPLACE}; claude plugin install vergil@vergil`;
}

/**
 * Returns the .gitignore content with .vergil/ added, or undefined when it
 * is already ignored. Explanations stay out of version control by default.
 */
export function withVergilIgnored(content: string | undefined): string | undefined {
  const lines = (content ?? "").split(/\r?\n/).map((l) => l.trim());
  if (lines.some((l) => /^\/?\.vergil\/?(\*\*?)?$/.test(l))) return undefined;
  const base = content ?? "";
  const sep = base === "" || base.endsWith("\n") ? "" : "\n";
  return `${base}${sep}# Vergil explanations (local; remove to share them with your team)\n.vergil/\n`;
}

/** Shell commands that install the Vergil plugin for Codex CLI. */
export function codexInstallCommand(): string {
  return `codex plugin marketplace add ${MARKETPLACE}; codex plugin add vergil@vergil`;
}

/** Shell command that updates the installed plugin to the latest release. */
export function updateCommand(agent: "claude" | "codex"): string {
  return agent === "claude"
    ? "claude plugin marketplace update vergil; claude plugin update vergil@vergil"
    : "codex plugin marketplace upgrade vergil"; // reinstalls the plugin too
}

/** The Codex setting that lets annotate run without an approval prompt. */
export const CODEX_APPROVAL_TABLE = '[plugins."vergil@vergil".mcp_servers.vergil.tools.annotate]';

/**
 * Returns the Codex config.toml content with annotate allowed to run without
 * approval, or undefined when the setting is already there. Appending a new
 * table at the end keeps the rest of the file untouched.
 */
export function withCodexApproval(content: string | undefined): string | undefined {
  const base = content ?? "";
  if (base.includes(CODEX_APPROVAL_TABLE)) return undefined;
  const sep = base === "" ? "" : base.endsWith("\n\n") ? "" : base.endsWith("\n") ? "\n" : "\n\n";
  return `${base}${sep}# Vergil: record explanations without an approval prompt (it only writes .vergil/)\n${CODEX_APPROVAL_TABLE}\napproval_mode = "approve"\n`;
}

// ---- setup section ----------------------------------------------------------

/**
 * Why a block has no explanation, when Vergil recorded it itself. When a
 * summary was written on request since, says so: the note is about the
 * agent's why, not about the text shown above it.
 */
export function skippedNote(a: Annotation, t: T): string | undefined {
  if (a.why) return undefined;
  const note = skippedReason(a, t);
  if (!note) return undefined;
  return a.summary ? `${note} ${t("The summary was written on request.")}` : note;
}

function skippedReason(a: Annotation, t: T): string | undefined {
  switch (a.skipped) {
    case "trivial":
      return t("Obvious change (import, comment or spacing): no explanation asked.");
    case "agent":
      return t("The agent judged this change obvious and did not explain it.");
    case "off":
      return t("Explanations are off: the agent did not explain this change.");
    case "ignored":
      return t("The agent did not explain this change.");
  }
  return undefined;
}

export function explanationLevelLabel(level: string, t: T): string {
  return (
    { always: t("every change"), essential: t("only what is not obvious"), off: t("never") } as Record<string, string>
  )[level] ?? t("every change");
}

function sourceLabel(src: SetupSetting["source"], t: T): string {
  return {
    default: t("default"),
    "user file": t("user file"),
    "project file": t("project file"),
    environment: t("IDE settings or plugin option"),
  }[src];
}

/** How far an agent got, undefined when the backend saw no plugin. */
export function checklist(a: SetupAgent, root: string, t: T): Checklist | undefined {
  if (!a.steps?.length) return undefined;
  const labels = {
    plugin: t("Plugin installed"),
    hook: t("Agent seen in this project"),
    mcp: t("Vergil's tools running (MCP server)"),
    explained: t("First explanation written"),
  };
  const items = a.steps.map((s) => ({ label: labels[s.id], state: s.state }));
  if (a.problem) return { agent: a.name, items, problem: true, ...problemHint(a, t) };
  return { agent: a.name, items, problem: false, hint: nextHint(a, root, t) };
}

/**
 * The checklists of the empty list: every agent on the way to its first
 * explanation; once one works, only those with a problem.
 */
export function emptyChecklists(st: SetupStatus, t: T): Checklist[] {
  const all = st.agents.flatMap((a) => checklist(a, st.root, t) ?? []);
  const works = all.some((c) => !c.problem && !c.hint);
  return works ? all.filter((c) => c.problem) : all;
}

function problemHint(a: SetupAgent, t: T): Pick<Checklist, "hint" | "action"> {
  switch (a.problem) {
    case "hooksSilent":
      return { hint: t("Codex does not run the Vergil hooks, so changes are not recorded. Type /hooks in Codex and trust them.") };
    case "mcpSilent":
      return {
        hint: t("{0} changed code without explaining it, and Vergil's tools were never seen running. Type /mcp in {0} to check the vergil server, then restart the agent.", a.name),
      };
    case "notExplained":
      return { hint: t("{0} did not explain its last changes, even when asked. Type /mcp in {0} to check that the vergil server is connected and annotate is allowed.", a.name) };
    case "pluginOld":
      return {
        hint: t("The plugin of {0} is older than this extension. Update it, then restart the agent.", a.name),
        action: { label: t("Update"), message: { type: "updatePlugin", agent: a.id } },
      };
    case "extensionOld":
      return { hint: t("The plugin of {0} is newer than this extension: update the Vergil extension.", a.name) };
  }
  return {};
}

function nextHint(a: SetupAgent, root: string, t: T): string | undefined {
  const waiting = a.steps?.find((s) => s.state !== "ok")?.id;
  if (!waiting) return undefined;
  if (waiting !== "hook") return t("Ask the agent for a change: Vergil explains it here.");
  const start = t("Start {0} in {1} and ask for a change.", a.name, root);
  const silent =
    a.id === "codex"
      ? t("Already done? Type /hooks in Codex and trust the Vergil hooks.")
      : t("Already done? Restart it: plugins are loaded when it starts.");
  return `${start} ${silent}`;
}

/** The setup section of the sidebar, from setup/status and the last detail test. */
export function setupView(
  st: SetupStatus,
  t: T,
  opts: { test?: DetailCheck | "running"; devPlugin?: string; step?: boolean; quiz?: boolean; sharing?: Sharing } = {},
): SetupView {
  const agents: SetupRow[] = st.agents.map((a) => {
    const list = checklist(a, st.root, t);
    const row = agentRow(a);
    if (!list || (!list.problem && !list.hint)) return row;
    return { ...row, state: list.problem ? "warn" : row.state, checklist: list };
  });
  function agentRow(a: SetupAgent): SetupRow {
    if (a.connected && a.needsApproval) {
      return {
        label: a.name,
        value: t("connected"),
        note: t("asks before every explanation"),
        state: "warn",
        action: { label: t("Allow"), message: { type: "allowCodex" } },
      };
    }
    if (a.connected) {
      const note = [a.version ? t("plugin {0}", a.version) : "", a.os ? t("runs on {0}", a.os) : ""].filter(Boolean).join(" \u00b7 ");
      return { label: a.name, value: t("connected"), note: note || undefined, state: "ok" };
    }
    if (a.steps?.length) return { label: a.name, value: t("development plugin"), state: "ok" };
    if (!a.cli) return { label: a.name, value: t("not installed"), state: "off" };
    return { label: a.name, value: t("not connected"), state: "off", action: { label: t("Connect"), message: { type: "connect", agent: a.id } } };
  }
  const lang = st.language.value || t("the language you write to the agent in");
  const detail = st.detailProvider.value === "off" ? t("off") : `${st.detailProvider.value} \u00b7 ${st.detailModel.value || "?"}`;
  const whys = st.whysToAgent?.value === "on";
  const settings: SetupRow[] = [
    { label: t("Language"), value: lang, note: sourceLabel(st.language.source, t) },
    {
      label: t("Explanations"),
      value: explanationLevelLabel(st.explanations?.value ?? "always", t),
      note: sourceLabel(st.explanations?.source ?? "default", t),
      action: { label: t("Change"), message: { type: "explanations" } },
    },
    {
      label: t("Detail model"),
      value: detail,
      note: sourceLabel(st.detailProvider.source === "default" ? st.detailModel.source : st.detailProvider.source, t),
      action: st.detailProvider.value === "off" ? undefined : { label: t("Test"), message: { type: "testDetail" } },
    },
    {
      label: t("Step mode"),
      value: opts.step ? t("on") : t("off"),
      note: t("the agent stops after each change"),
      action: { label: opts.step ? t("Turn off") : t("Turn on"), message: { type: "stepMode", on: !opts.step } },
    },
    {
      label: t("Whys to the agent"),
      value: whys ? t("on") : t("off"),
      note: t("approved whys of the code it is changing"),
      action: { label: whys ? t("Turn off") : t("Turn on"), message: { type: "whysToAgent", on: !whys } },
    },
    {
      label: t("Quiz me"),
      value: opts.quiz ? t("on") : t("off"),
      note: t("in the explanation card"),
      action: { label: opts.quiz ? t("Turn off") : t("Turn on"), message: { type: "setQuiz", on: !opts.quiz } },
    },
  ];
  if (opts.sharing && opts.sharing !== "none") {
    const shared = opts.sharing === "shared";
    settings.push({
      label: t("Team"),
      value: shared ? t("explanations and flows shared with git") : t("explanations stay on this computer"),
      note: shared ? t("your requests and caches stay local") : t(".vergil/ is in .gitignore"),
      action: { label: shared ? t("Keep local") : t("Share"), message: { type: "sharing", shared: !shared } },
    });
  }
  let test: SetupView["test"];
  if (opts.test === "running") test = { state: "running", text: t("Testing the detail model...") };
  else if (opts.test?.ok) test = { state: "ok", text: t("{0} answered in {1} s", opts.test.model ?? "", (opts.test.millis / 1000).toFixed(1)) };
  else if (opts.test) test = { state: "error", text: opts.test.error ?? t("no answer") };
  const anyConnected = st.agents.some((a) => a.connected) || !!opts.devPlugin;
  return {
    open: !anyConnected || st.agents.some((a) => a.needsApproval || a.problem) || !!st.configError || test?.state === "error",
    agents,
    settings,
    test,
    error: st.configError,
    devPlugin: opts.devPlugin,
  };
}

// ---- export and sharing -------------------------------------------------------

/**
 * The explanations of one request as Markdown, for a pull request
 * description or a review: grouped by file, in the order they were made.
 */
export function requestMarkdown(s: Session, at: (a: Annotation) => { startLine: number; endLine: number } | undefined, t: T): string {
  const p = progress(s);
  const out = [`## ${s.title || t("Changes of {0}", s.startedAt ? new Date(s.startedAt).toLocaleString() : "")}`, ""];
  const files = [...new Set(s.annotations.map((a) => a.anchor.file))];
  out.push(t("{0} changes in {1} files \u00b7 {2} approved", p.total, files.length, p.approved), "");
  for (const file of files) {
    out.push(`### \`${file}\``, "");
    for (const a of s.annotations.filter((x) => x.anchor.file === file)) {
      const r = at(a);
      const where = a.kind === "removed" || !r ? "" : ` \u00b7 ${t("lines {0}-{1}", r.startLine, r.endLine)}`;
      const name = a.anchor.symbol ? `\`${a.anchor.symbol}\`` : t("(top level)");
      const why = (a.why ?? "").replace(/\s+/g, " ").trim();
      const note = why ? "" : skippedNote(a, t);
      out.push(`- **${name}** (${kindLabel(a.kind, t).toLowerCase()}${where})${why ? `: ${why}` : note ? ` \u2014 _${note}_` : ""}`);
      if (a.tags?.length) out.push(`  ${t("To verify ({0}):", a.tags.map((x) => tagLabel(x, t)).join(", "))} ${(a.check ?? "").replace(/\s+/g, " ").trim()}`);
      if (a.summary) out.push(`  ${t("What it does:")} ${a.summary.replace(/\s+/g, " ").trim()}`);
    }
    out.push("");
  }
  return out.join("\n").trimEnd() + "\n";
}

/** Whether .vergil/ is kept out of git ("local"), partly versioned ("shared"), or neither. */
export type Sharing = "local" | "shared" | "none";

const vergilLine = /^!?\/?\.vergil(\/.*)?$/;

export function vergilSharing(gitignore: string | undefined): Sharing {
  const lines = (gitignore ?? "").split(/\r?\n/).map((l) => l.trim());
  if (lines.includes("!.vergil/annotations/")) return "shared";
  return lines.some((l) => /^\/?\.vergil\/?(\*\*?)?$/.test(l)) ? "local" : "none";
}

/**
 * The .gitignore with Vergil's lines replaced. Shared: explanations, flows
 * and the project settings go into git; the user's requests (which may say
 * private things), raw edits, caches and the IDE state stay local.
 */
export function withVergilSharing(gitignore: string | undefined, shared: boolean): string {
  const kept = (gitignore ?? "").split(/\r?\n/).filter((l) => !vergilLine.test(l.trim()) && !l.trim().startsWith("# Vergil"));
  while (kept.length && kept[kept.length - 1]!.trim() === "") kept.pop();
  const block = shared
    ? ["# Vergil: explanations and flows are shared; requests and caches stay local", ".vergil/*", "!.vergil/annotations/", "!.vergil/traces/", "!.vergil/config.json"]
    : ["# Vergil explanations (local; remove to share them with your team)", ".vergil/"];
  return [...kept, ...(kept.length ? [""] : []), ...block, ""].join("\n");
}

// ---- guided flows -----------------------------------------------------------

export function traceItems(list: TraceSummary[], t: T): TraceItem[] {
  return list.map((x) => ({
    id: x.id,
    title: x.title,
    caption: x.branches
      ? t("{0} steps \u00b7 {1} branch points", x.steps, x.branches)
      : t("{0} steps", x.steps),
    warning: x.unverified ? t("{0} not verified", x.unverified) : undefined,
  }));
}

/**
 * Numbers the steps in reading order (depth first, branches in order) and
 * lays the graph out as nested branches. A step reached again (where two
 * paths join) appears once; later it is a link back to it.
 */
export function traceMap(tr: Trace, current: string | undefined, visited: Set<string>): MapNode[] {
  const byId = new Map(tr.steps.map((s) => [s.id, s]));
  const numbers = new Map<string, number>();
  const walk = (start: string): MapNode[] => {
    const nodes: MapNode[] = [];
    for (let id: string | undefined = start; id; ) {
      const st = byId.get(id);
      if (!st) break;
      const seen = numbers.get(id);
      if (seen !== undefined) {
        nodes.push({ kind: "ref", id, n: seen, symbol: st.anchor.symbol ?? st.anchor.file });
        break;
      }
      numbers.set(id, numbers.size + 1);
      const file = st.anchor.file.split("/").pop() ?? st.anchor.file;
      const node: MapNode = {
        kind: "step",
        id,
        n: numbers.get(id)!,
        symbol: st.anchor.symbol ?? file,
        where: st.verified ? `${file}:${st.range.startLine}` : file,
        state: id === current ? "current" : visited.has(id) ? "visited" : "plain",
        unverified: !st.verified || st.state === "lost",
      };
      nodes.push(node);
      const next: TraceNext[] = st.next ?? [];
      if (next.length > 1) {
        node.branches = next.map((n) => ({ condition: n.condition ?? "", nodes: walk(n.to) }));
        break;
      }
      id = next[0]?.to;
    }
    return nodes;
  };
  return walk(tr.entry);
}

/** Step numbers in reading order, as traceMap assigns them. */
export function traceNumbers(map: MapNode[]): Map<string, number> {
  const out = new Map<string, number>();
  const visit = (nodes: MapNode[]) => {
    for (const n of nodes) {
      if (n.kind === "step") {
        out.set(n.id, n.n);
        n.branches?.forEach((b) => visit(b.nodes));
      }
    }
  };
  visit(map);
  return out;
}

export function traceView(tr: Trace, current: string | undefined, history: string[], t: T): TraceView {
  const visited = new Set(history);
  const branches = tr.steps.filter((s) => (s.next?.length ?? 0) > 1 && visited.has(s.id)).length;
  const seen = visited.size === 1 ? t("1 step seen") : t("{0} steps seen", visited.size);
  return {
    title: tr.title,
    query: tr.query,
    map: traceMap(tr, current, visited),
    caption: branches ? `${seen} \u00b7 ${branches === 1 ? t("1 branch point") : t("{0} branch points", branches)}` : seen,
    canBack: history.length > 1,
  };
}

/** The command that asks the agent for a flow, for the text the user typed. */
export function traceCommand(query: string): string {
  return `/vergil:trace "${query.trim().replace(/\s+/g, " ").replace(/"/g, "'")}"`;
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

/** Markdown of the card shown next to the current step. */
export function traceCardMarkdown(tr: Trace, stepId: string, t: T): string {
  const st = tr.steps.find((s) => s.id === stepId);
  if (!st) return "";
  const numbers = traceNumbers(traceMap(tr, undefined, new Set()));
  const byId = new Map(tr.steps.map((s) => [s.id, s]));
  const next = st.next ?? [];
  const head = [
    `<span style="color:#E8B04B;background-color:#2a2618;">&nbsp;${t("Step {0} of {1}", numbers.get(stepId) ?? "?", tr.steps.length)}&nbsp;</span>`,
    code(st.anchor.symbol ?? st.anchor.file),
    next.length > 1 ? t("branch point") : "",
  ].filter(Boolean);
  const parts = [head.join(" &nbsp; "), escapeMd(st.text)];
  if (!st.verified || st.state === "lost") parts.push(`$(warning) ${t("Not verified: this code could not be found.")}`);
  else if (st.state === "changed") parts.push(`$(warning) ${t("The code changed since this flow was written.")}`);
  const target = (n: TraceNext) => byId.get(n.to)?.anchor.symbol ?? n.to;
  if (next.length > 1) {
    parts.push(`**${t("Which branch do you want to follow?")}**`);
    // One branch per line: side by side they read as a single link.
    parts.push(
      next
        .map((n) => {
          const link = `[$(arrow-right) ${numbers.get(n.to) ?? "?"} \u00b7 ${code(target(n))}](${commandUri("vergil.traceStep", n.to)})`;
          return n.condition ? `- **${escapeMd(n.condition)}** &nbsp; ${link}` : `- ${link}`;
        })
        .join("\n"),
    );
  } else if (next.length === 1) {
    parts.push(`[${t("Next")} $(arrow-right) ${code(target(next[0]!))}](${commandUri("vergil.traceStep", next[0]!.to)})`);
  } else {
    parts.push(`${t("End of the flow.")} [${t("Export to CodeTour")}](${commandUri("vergil.exportTrace")})`);
  }
  return parts.join("\n\n");
}
