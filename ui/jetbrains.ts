// Entry point of the page in the JetBrains tool window. The plugin sends its
// data and modes (Raw); the views and the rules on what comes next are
// computed here, with the same code as VS Code.
import "./jetbrains-host";
import "./sidebar";
import italian from "../apps/vscode/l10n/bundle.l10n.it.json";
import {
  type T, awaiting, bulkApproval, claudeInstallCommand, codexInstallCommand, currentQuiz, fmt, groupSessions, kindLabel, nextAnnotation, parseVersion, positionInSession, previousAnnotation, requestMarkdown, skippedNote, tagLabel, traceArgs, traceCommand, traceMap, traceNumbers, updateCommand, vergilSharing, withCodexApproval, withVergilIgnored, withVergilSharing,
} from "./logic";
import { type FlowMode, type StateInput, linesView, sidebarState } from "./state";
import type { Annotation, Prompt, Related, Resolved } from "./types";

interface Raw extends Pick<StateInput, "currentId" | "filter" | "stepOn" | "traces" | "setup" | "detailTest" | "devPlugin" | "quiz" | "flow" | "historyMode" | "overviewMode" | "quizMode" | "lines"> {
  language: string;
  /** Content of the .gitignore; absent outside a git repository. */
  gitignore?: string;
  annotations: Annotation[];
  prompts: Prompt[];
  /** By file, then as anchors/resolve gives them. */
  resolved: Record<string, Resolved[]>;
  /** Go to links, by annotation id. */
  related: Record<string, Related[]>;
}

let raw: Raw;
let input: StateInput;
let t: T = fmt;

function update(next: Raw): void {
  raw = next;
  const messages = raw.language === "it" ? (italian as Record<string, string>) : {};
  t = (m, ...args) => fmt(messages[m] ?? m, ...args);
  const byId = new Map(raw.annotations.map((a) => [a.id, a]));
  const resolved = new Map(Object.values(raw.resolved).flatMap((list) => list.map((r) => [r.id, r] as const)));
  input = {
    ...raw,
    sharing: raw.gitignore === undefined ? undefined : vergilSharing(raw.gitignore),
    sessions: groupSessions(raw.annotations, raw.prompts),
    annotation: (id) => byId.get(id),
    resolvedOf: (a) => resolved.get(a.id),
  };
  window.dispatchEvent(new MessageEvent("message", { data: { type: "state", state: sidebarState(input, t) } }));
}

// ---- cards --------------------------------------------------------------------
// Shown by a Swing text pane between the lines of the editor: HTML 3.2, inline
// colours that read on light and dark themes, links as "vergil:<command>?<args>".

function esc(text: string): string {
  return text.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;");
}

function link(label: string, command: string, ...args: unknown[]): string {
  return `<a href="vergil:${command}?${encodeURIComponent(JSON.stringify(args))}">${esc(label)}</a>`;
}

const strong = (text: string) => `<b>${esc(text)}</b>`;
const code = (text: string) => `<code>${esc(text)}</code>`;
const block = (html: string) => `<p>${html}</p>`;
const links = (list: string[]) => block(list.join(" &nbsp;&middot;&nbsp; "));

function card(id: string): string {
  const a = input.annotation(id);
  if (!a) return "";
  const r = input.resolvedOf(a);
  const range = r?.range ?? a.anchor.range;
  const pos = positionInSession(input.sessions, id);
  const out = [
    block([strong(kindLabel(a.kind, t)), code(a.anchor.symbol || a.anchor.file), esc(t("lines {0}-{1}", range.startLine, range.endLine)), pos ? esc(t("Change {0} of {1}", pos.index, pos.total)) : ""].filter(Boolean).join(" &middot; ")),
  ];
  if (r?.state === "changed") out.push(block(esc(`\u26a0 ${t("The code changed after this explanation; it may no longer be accurate.")}`)));
  if (a.summary) out.push(block(strong(a.summary)));
  if (a.summary && r?.detailStale) out.push(block(`${esc(`\u26a0 ${t("The code changed after the detailed explanation.")}`)} ${link(t("Regenerate"), "regenerate", id)}`));
  if (a.tags?.length) out.push(block(`<u>${a.tags.map((x) => esc(tagLabel(x, t))).join(", ")}</u>: ${strong(a.check ?? "")}`));
  const note = skippedNote(a, t);
  if (a.why) out.push(block(`${strong(t("Why"))}: ${esc(a.why)}`));
  else if (note) out.push(block(`<i>${esc(note)}</i>`));
  if (a.status === "changes" && a.feedback) out.push(block(`${strong(t("Correction requested"))}: ${esc(a.feedback)}`));
  const related = raw.related[id] ?? a.related ?? [];
  if (related.length) {
    const relation = (x: string) => ({ calls: t("calls"), "called-by": t("called by"), uses: t("uses") })[x] ?? x;
    out.push(block(`${strong(t("Related"))}: ${related.map((x) => link(`${relation(x.relation)} ${x.symbol}`, "goToSymbol", x.symbol, x.file ?? "", x.line ?? 0)).join(" &middot; ")}`));
  }
  const waiting = input.stepOn && awaiting(input.sessions).includes(a);
  out.push(
    links([
      ...(a.kind === "removed" ? [] : [link(t("Line by line"), "lines", id), ...(input.quiz ? [link(t("Quiz me"), "quiz", id)] : [])]),
      ...(a.status === "approved"
        ? [`${esc(`\u2713 ${t("Approved")}`)} ${link(t("Undo"), "unapprove", id)}`]
        : waiting
          ? [link(t("Approve and continue"), "approve", id), link(t("Ask for a correction"), "requestChanges", id)]
          : [link(t("I have read it, approve"), "approve", id)]),
      link(`${t("Next")} \u2192`, "next", id),
    ]),
  );
  return out.join("");
}

function flowCard(f: FlowMode): string {
  const steps = new Map(f.trace.steps.map((s) => [s.id, s]));
  const st = steps.get(f.current);
  if (!st) return "";
  const numbers = traceNumbers(traceMap(f.trace, undefined, new Set()));
  const name = (id: string) => steps.get(id)?.anchor.symbol ?? id;
  const out = [block(`${strong(t("Step {0} of {1}", numbers.get(st.id) ?? "?", steps.size))} &middot; ${code(st.anchor.symbol ?? st.anchor.file)}`), block(esc(st.text))];
  if (!st.verified || st.state === "lost") out.push(block(esc(`\u26a0 ${t("Not verified: this code could not be found.")}`)));
  else if (st.state === "changed") out.push(block(esc(`\u26a0 ${t("The code changed since this flow was written.")}`)));
  const next = st.next ?? [];
  if (next.length > 1) {
    out.push(block(strong(t("Which branch do you want to follow?"))));
    for (const n of next) out.push(block(`${n.condition ? `${strong(n.condition)} ` : ""}${link(`\u2192 ${numbers.get(n.to) ?? "?"} \u00b7 ${name(n.to)}`, "traceStep", n.to)}`));
  } else if (next[0]) out.push(links([link(`${t("Next")} \u2192 ${name(next[0].to)}`, "traceStep", next[0].to)]));
  else out.push(links([esc(t("End of the flow.")), link(t("Export to CodeTour"), "exportTrace")]));
  return out.join("");
}

// ---- questions of the plugin ----------------------------------------------------

/** What the plugin asks the page (Page.call); answers are JSON. */
const questions: Record<string, (...args: string[]) => unknown> = {
  card,
  flowCard: () => (input.flow ? flowCard(input.flow) : ""),
  next: (from) => nextAnnotation(input.sessions, from || undefined)?.id,
  previous: (from) => previousAnnotation(input.sessions, from || undefined)?.id,
  awaiting: () => awaiting(input.sessions).map((a) => a.id),
  requests: () => input.sessions.map((s) => ({ id: s.id, title: s.title || s.startedAt, ids: s.annotations.map((a) => a.id) })),
  bulk: (id, obvious) => {
    const s = input.sessions.find((x) => x.id === id);
    const b = s && bulkApproval(s, obvious === "true");
    return b && { ids: b.ids, unopened: b.unopened.map((a) => ({ id: a.id, text: `${a.anchor.symbol || a.anchor.file}: ${a.check ?? ""}` })) };
  },
  markdown: (id) => {
    const s = input.sessions.find((x) => x.id === id);
    return s && requestMarkdown(s, (a) => input.resolvedOf(a)?.range ?? a.anchor.range, t);
  },
  openQuiz: (id) => {
    const a = input.annotation(id!);
    const q = a && currentQuiz(a.quizzes, !!input.resolvedOf(a)?.quizStale);
    return q ? a.quizzes!.indexOf(q) : undefined;
  },
  traceCommand: (query) => traceCommand(query!),
  /** Arguments that make Claude Code write a flow in the background. */
  traceArgs: (pluginDir) => traceArgs(pluginDir || undefined),
  /** The .gitignore with .vergil/ added; no answer when it is already there. */
  ignored: (gitignore) => withVergilIgnored(gitignore),
  /** What to type in a terminal to connect or update an agent. */
  agentCommand: (what, agent, version) => (what === "updatePlugin" ? updateCommand(agent as "claude" | "codex") : agent === "codex" ? codexInstallCommand() : claudeInstallCommand(parseVersion(version ?? ""))),
  /** The .gitignore that shares the explanations, or keeps them local. */
  shared: (gitignore, on) => withVergilSharing(gitignore, on === "true"),
  codexApproval: (config) => withCodexApproval(config),
  /** The current line-by-line step. */
  step: () => {
    const v = linesView(input.lines, input);
    return v && { index: v.index, count: v.steps.length, symbol: v.symbol, range: v.loading ? undefined : v.steps[v.index]?.range };
  },
};

function ask(id: number, name: string, args: string[]): void {
  let answer: { result?: unknown; error?: string };
  try {
    answer = { result: input ? questions[name]!(...args) : undefined };
  } catch (e) {
    answer = { error: String(e) };
  }
  window.vergilPost(JSON.stringify({ type: "answer", id, ...answer }));
}

Object.assign(window, { vergilUpdate: update, vergilAsk: ask });
