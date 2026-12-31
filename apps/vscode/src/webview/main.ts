// Sidebar webview: renders the state the extension sends and reports clicks.
// It holds no logic: everything it shows is computed in logic.ts.
import type { HistoryView, Checklist, LinesView, MapNode, OverviewView, SetupRow, SetupView, SidebarGroup, SidebarItem, SidebarState, StepView, QuizView, TraceView, WebviewMessage } from "../logic";

declare function acquireVsCodeApi(): { postMessage(msg: unknown): void };

const vscode = acquireVsCodeApi();
const post = (m: WebviewMessage) => vscode.postMessage(m);
const root = document.getElementById("root")!;
let state: SidebarState | undefined;

function h<K extends keyof HTMLElementTagNameMap>(
  tag: K,
  props: { class?: string; title?: string; onclick?: (e: MouseEvent) => void; disabled?: boolean } = {},
  ...children: Array<Node | string | undefined | false>
): HTMLElementTagNameMap[K] {
  const el = document.createElement(tag);
  if (props.class) el.className = props.class;
  if (props.title) el.title = props.title;
  const onclick = props.onclick;
  if (onclick) el.addEventListener("click", (e) => onclick(e as MouseEvent));
  if (props.disabled) el.setAttribute("disabled", "");
  for (const c of children) if (c !== undefined && c !== false) el.append(c);
  return el;
}

function fill(template: string, ...args: Array<string | number>): string {
  return template.replace(/\{(\d+)\}/g, (m, i: string) => String(args[Number(i)] ?? m));
}

function progressBar(done: number, total: number): HTMLElement {
  const bar = h("div", { class: "progress" }, h("div", { class: "progress-fill" }));
  (bar.firstChild as HTMLElement).style.width = total ? `${(100 * done) / total}%` : "0";
  return bar;
}

function item(it: SidebarItem): HTMLElement {
  const s = state!.strings;
  const row = h(
    "div",
    { class: `item${it.current ? " current" : ""}`, title: `${it.file} \u00b7 ${it.stateLabel}`, onclick: () => post({ type: "reveal", id: it.id }) },
    h("span", { class: `dot ${it.state}` }),
    h("div", { class: "item-text" }, h("div", { class: "symbol" }, it.symbol), h("div", { class: "meta" }, `${it.file} \u00b7 ${it.stateLabel}`, it.reason ? ` \u00b7 ${it.reason}` : undefined),
      it.tags.length > 0 && h("div", { class: "tags" }, ...it.tags.map((x) => h("span", { class: `tag ${x.id}` }, x.label))),
      it.check ? h("div", { class: "check-note" }, it.check) : undefined),
  );
  if (it.state !== "approved") {
    row.append(
      h("button", {
        class: "icon approve",
        title: s.approve,
        onclick: (e) => {
          e.stopPropagation();
          post({ type: "approve", id: it.id });
        },
      }, "\u2713"),
    );
  }
  row.append(
    h("button", {
      class: "icon delete",
      title: s.removeExplanation,
      onclick: (e) => {
        e.stopPropagation();
        post({ type: "removeExplanation", id: it.id });
      },
    }, "\u00d7"),
  );
  return row;
}

function requestLinks(g: SidebarGroup): HTMLElement {
  const s = state!.strings;
  return h(
    "span",
    { class: "request-links" },
    ...(g.canApprove ? [h("a", { class: "link small-link", onclick: () => post({ type: "approveAll", id: g.id, obvious: false }) }, s.approveAll), " \u00b7 "] : []),
    h("a", { class: "link small-link", onclick: () => post({ type: "overview", id: g.id }) }, s.overview),
    " \u00b7 ",
    h("a", { class: "link small-link", onclick: () => post({ type: "exportRequest", id: g.id }) }, s.exportRequest),
    " \u00b7 ",
    h("a", { class: "link small-link", onclick: () => post({ type: "removeRequest", id: g.id }) }, s.remove),
  );
}

const obviousOpen = new Map<string, boolean>(); // the user's choice, by request

function items(g: SidebarGroup): HTMLElement {
  const s = state!.strings;
  const box = h("div", { class: "items" }, ...g.items.map(item));
  const low = g.obvious;
  if (low) {
    const d = h("details", { class: "obvious" });
    d.open = obviousOpen.get(g.id) ?? low.open;
    const summary = h("summary", {}, h("span", { class: "caption" }, low.label));
    summary.addEventListener("click", () => obviousOpen.set(g.id, !d.open));
    if (low.canApprove) {
      summary.append(
        " \u00b7 ",
        h("a", {
          class: "link small-link",
          onclick: (e) => {
            e.preventDefault(); // do not fold or unfold
            e.stopPropagation();
            post({ type: "approveAll", id: g.id, obvious: true });
          },
        }, s.approveAll),
      );
    }
    d.append(summary, ...low.items.map(item));
    box.append(d);
  }
  if (!g.items.length && !low) box.append(h("div", { class: "meta" }, s.nothingHere));
  return box;
}

function filters(): HTMLElement | undefined {
  const list = state!.filters;
  if (!list?.length) return undefined;
  const bar = h("div", { class: "filters" }, ...list.map((f) => {
    const b = h("button", { class: `chip${f.active ? " on" : ""}`, onclick: () => post({ type: "filter", filter: f.id }) }, f.label);
    b.setAttribute("aria-pressed", String(f.active));
    return b;
  }));
  bar.setAttribute("role", "group");
  bar.setAttribute("aria-label", state!.strings.filter ?? "");
  return bar;
}

function group(g: SidebarGroup, current: boolean): HTMLElement {
  const s = state!.strings;
  if (current) {
    return h(
      "section",
      { class: "group current-group" },
      h("div", { class: "label" }, s.currentRequest),
      h("div", { class: "title" }, g.title),
      progressBar(g.approved, g.total),
      h("div", { class: "caption row" }, h("span", {}, g.caption), requestLinks(g)),
      items(g),
    );
  }
  const details = h("details", { class: "group" });
  details.append(h("summary", {}, h("span", { class: "title small" }, g.title), h("span", { class: "caption" }, ` \u00b7 ${g.approved}/${g.total}`)));
  details.append(items(g), requestLinks(g));
  return details;
}

function flows(): HTMLElement {
  const s = state!.strings;
  const items = state!.traces ?? [];
  const out = h(
    "section",
    { class: "flows" },
    h("div", { class: "row label section" }, h("span", {}, s.flows), h("a", { class: "link", onclick: () => post({ type: "newTrace" }) }, `+ ${s.newFlow}`)),
  );
  if (items.length === 0) out.append(h("div", { class: "meta" }, s.flowHint));
  for (const it of items) {
    out.append(
      h(
        "div",
        { class: "item flow", onclick: () => post({ type: "openTrace", id: it.id }) },
        h("span", { class: "flow-icon" }, "\u2933"),
        h("div", { class: "item-text" }, h("div", { class: "title small" }, it.title), h("div", { class: "meta" }, it.caption, it.warning ? h("span", { class: "warn-text" }, ` \u00b7 ${it.warning}`) : undefined)),
        h("button", {
          class: "icon delete",
          title: s.delete,
          onclick: (e) => {
            e.stopPropagation();
            post({ type: "deleteTrace", id: it.id });
          },
        }, "\u00d7"),
      ),
    );
  }
  out.append(h("a", { class: "link small-link", onclick: () => post({ type: "importTour" }) }, s.importTour));
  return out;
}

function mapNodes(nodes: MapNode[]): HTMLElement {
  const s = state!.strings;
  const box = h("div", { class: "map-chain" });
  for (const n of nodes) {
    if (n.kind === "ref") {
      box.append(h("div", { class: "map-ref", onclick: () => post({ type: "traceStep", id: n.id }) }, `\u21b3 ${n.n} \u00b7 ${n.symbol}`));
      continue;
    }
    box.append(
      h(
        "div",
        { class: `map-node ${n.state}${n.unverified ? " unverified" : ""}`, onclick: () => post({ type: "traceStep", id: n.id }) },
        h("span", { class: "map-n" }, String(n.n)),
        h("div", { class: "item-text" }, h("div", { class: "symbol" }, n.symbol), h("div", { class: "meta" }, n.where, n.unverified ? h("span", { class: "warn-text" }, ` \u00b7 ${s.notVerified}`) : undefined)),
      ),
    );
    for (const b of n.branches ?? []) {
      box.append(h("div", { class: "map-branch" }, h("div", { class: "map-cond" }, b.condition), mapNodes(b.nodes)));
    }
  }
  return box;
}

function traceMode(v: TraceView): HTMLElement {
  const s = state!.strings;
  const head = h(
    "div",
    { class: "lines-head" },
    h("div", { class: "row" }, h("span", { class: "label accent" }, s.flow), h("a", { class: "link", onclick: () => post({ type: "list" }) }, `\u2190 ${s.backToList}`)),
    h("div", { class: "title" }, v.title),
    v.query ? h("div", { class: "meta" }, `/vergil:trace "${v.query}"`) : undefined,
  );
  const foot = h(
    "div",
    { class: "trace-foot" },
    h("button", { class: "secondary", disabled: !v.canBack, onclick: () => post({ type: "traceBack" }) }, `\u2190 ${s.back}`),
    h("span", { class: "caption" }, v.caption),
    h("button", { class: "secondary", onclick: () => post({ type: "exportTrace" }) }, s.exportTour),
  );
  return h("div", { class: "lines" }, head, h("div", { class: "steps map" }, mapNodes(v.map)), foot);
}

function step(v: StepView): HTMLElement {
  const s = state!.strings;
  const toggle = h("button", { class: `switch${v.on ? " on" : ""}`, title: s.stepMode, onclick: () => post({ type: "stepMode", on: !v.on }) }, h("span", {}));
  toggle.setAttribute("role", "switch");
  toggle.setAttribute("aria-checked", String(v.on));
  const box = h("section", { class: `step-mode${v.waiting ? " waiting" : ""}` }, h("div", { class: "row" }, h("span", { class: "label" }, s.stepMode), toggle));
  const w = v.waiting;
  if (!w) {
    box.append(h("div", { class: "meta" }, v.on ? s.stepOn : s.stepOff));
    return box;
  }
  box.append(
    h("div", { class: "step-what", onclick: () => post({ type: "reveal", id: w.id }) }, `${s.stepWaiting} `, h("span", { class: "symbol" }, w.symbol)),
    h("button", { class: "primary", onclick: () => post({ type: "approve", id: w.id }) }, s.approveGo),
    h("button", { class: "secondary", onclick: () => post({ type: "requestChanges", id: w.id }) }, s.requestChanges),
  );
  return box;
}

function quiz(v: QuizView): HTMLElement {
  const s = state!.strings;
  const head = h(
    "div",
    { class: "lines-head" },
    h("div", { class: "row" }, h("span", { class: "label accent" }, s.quiz), h("a", { class: "link", onclick: () => post({ type: "list" }) }, `\u2190 ${s.backToList}`)),
    h("div", { class: "symbol big" }, v.symbol),
    v.caption ? h("div", { class: "caption" }, v.caption) : h("div", { class: "caption" }, s.quizHint),
  );
  const body = h("div", { class: "steps" });
  if (v.loading) {
    body.append(h("div", { class: "card loading" }, h("div", { class: "caption" }, s.quizLoading), h("div", { class: "sk" }), h("div", { class: "sk short" }), h("div", { class: "sk mid" })));
  } else if (v.error) {
    body.append(h("div", { class: "card warn" }, h("div", {}, v.error), h("button", { class: "secondary", onclick: () => post({ type: "quizAnother" }) }, s.retry)));
  } else if (v.question) {
    if (v.stale) body.append(h("div", { class: "card warn" }, `\u26a0 ${s.quizStale}`));
    body.append(h("div", { class: "quiz-question" }, v.question));
    const done = v.answer !== undefined;
    v.choices.forEach((c, i) => {
      const cls = !done ? "" : i === v.answer ? " right" : i === v.chosen ? " wrong" : " dim";
      body.append(h("button", { class: `choice${cls}`, disabled: done, onclick: () => post({ type: "quizAnswer", choice: i }) }, h("span", { class: "choice-key" }, String.fromCharCode(65 + i)), h("span", {}, c)));
    });
    if (done) {
      body.append(h("div", { class: `quiz-result ${v.chosen === v.answer ? "right" : "wrong"}` }, h("strong", {}, v.chosen === v.answer ? s.quizRight : s.quizWrong), " ", v.explanation ?? ""));
    }
  }
  const foot = h(
    "div",
    { class: "lines-foot" },
    h("button", { class: "secondary", onclick: () => post({ type: "list" }) }, `\u2190 ${s.backToList}`),
    h("button", { class: "primary", disabled: v.loading || (!!v.question && v.answer === undefined && !v.stale), onclick: () => post({ type: "quizAnother" }) }, s.quizAnother),
  );
  return h("div", { class: "lines" }, head, body, foot);
}

function overview(v: OverviewView): HTMLElement {
  const s = state!.strings;
  const head = h(
    "div",
    { class: "lines-head" },
    h("div", { class: "row" }, h("span", { class: "label accent" }, v.label), h("a", { class: "link", onclick: () => post({ type: "list" }) }, `\u2190 ${s.backToList}`)),
    h("div", { class: "symbol big" }, v.title),
    v.caption ? h("div", { class: "caption" }, v.caption) : undefined,
  );
  const body = h("div", { class: "steps" });
  if (v.loading) {
    body.append(h("div", { class: "card loading" }, h("div", { class: "caption" }, s.overviewLoading), h("div", { class: "sk" }), h("div", { class: "sk short" }), h("div", { class: "sk mid" })));
  } else if (v.error) {
    body.append(h("div", { class: "card warn" }, h("div", {}, v.error), h("button", { class: "secondary", onclick: () => post({ type: "overviewRegenerate" }) }, s.retry)));
  } else {
    if (v.summary) body.append(h("div", { class: "overview-summary" }, v.summary));
    if (v.items.length) body.append(h("div", { class: "label sub" }, s.readingOrder));
    for (const it of v.items) {
      body.append(
        h(
          "div",
          { class: "item overview-item", title: it.where, onclick: () => post({ type: "overviewItem", index: it.index }) },
          h("span", { class: "overview-n" }, String(it.index + 1)),
          h(
            "div",
            { class: "item-text" },
            h("div", { class: "symbol" }, it.symbol, it.state ? h("span", { class: `dot ${it.state}` }) : undefined),
            it.role ? h("div", { class: "role" }, it.role) : undefined,
            h("div", { class: "meta" }, it.where),
          ),
        ),
      );
    }
  }
  const foot = h(
    "div",
    { class: "lines-foot" },
    h("button", { class: "secondary", onclick: () => post({ type: "list" }) }, `\u2190 ${s.backToList}`),
    h("button", { class: "secondary", disabled: v.loading, onclick: () => post({ type: "overviewRegenerate" }) }, s.regenerate),
  );
  return h("div", { class: "lines" }, head, body, foot);
}

function history(v: HistoryView): HTMLElement {
  const s = state!.strings;
  const head = h(
    "div",
    { class: "lines-head" },
    h("div", { class: "row" }, h("span", { class: "label accent" }, s.history), h("a", { class: "link", onclick: () => post({ type: "list" }) }, `\u2190 ${s.backToList}`)),
    h("div", { class: "symbol big" }, v.title),
    h("div", { class: "caption" }, [v.where, v.caption].filter(Boolean).join(" \u00b7 ")),
  );
  const body = h("div", { class: "steps" });
  if (v.error) body.append(h("div", { class: "card warn" }, v.error));
  else if (!v.loading && !v.items.length) {
    body.append(h("div", { class: "empty" }, h("p", {}, s.historyEmpty), h("button", { class: "secondary", onclick: () => post({ type: "historyExplain" }) }, s.historyExplain)));
  }
  for (const it of v.items) {
    body.append(
      h(
        "div",
        { class: "history-item", onclick: () => post({ type: "historyItem", id: it.id }) },
        h("div", { class: "meta" }, [it.date, it.kind, it.symbol].filter(Boolean).join(" \u00b7 ")),
        it.why ? h("div", {}, it.why) : h("div", { class: "caption" }, it.note),
        it.tags.length > 0 && h("div", { class: "tags" }, ...it.tags.map((x) => h("span", { class: `tag ${x.id}` }, x.label))),
        it.check ? h("div", { class: "check-note" }, it.check) : undefined,
        it.request ? h("div", { class: "history-request" }, it.request) : undefined,
        h("div", { class: "meta" }, h("span", { class: it.approved ? "approved-text" : "" }, it.approval), it.changed ? ` \u00b7 ${it.changed}` : undefined),
      ),
    );
  }
  return h("div", { class: "lines" }, head, body);
}

function list(): HTMLElement {
  const out = listBody();
  return state!.step ? h("div", {}, step(state!.step), out) : out;
}

function listBody(): HTMLElement {
  const s = state!.strings;
  if (!state!.current) {
    const lists = state!.checklists ?? [];
    const empty = lists.length
      ? h("div", { class: "empty" }, h("p", {}, s.emptyList), ...lists.map((c) => h("div", {}, h("div", { class: "label sub" }, c.agent), checklist(c))))
      : state!.connected
      ? h("div", { class: "empty" }, h("p", {}, s.emptyConnected))
      : h("div", { class: "empty" }, h("p", {}, s.empty), h("button", { class: "primary", onclick: () => post({ type: "connect" }) }, s.connect));
    return h("div", {}, empty, flows());
  }
  const out = h("div", {}, filters(), group(state!.current, true));
  if (state!.earlier.length) {
    out.append(h("div", { class: "label section" }, s.earlier), ...state!.earlier.map((g) => group(g, false)));
  }
  out.append(flows());
  return out;
}

function lines(v: LinesView): HTMLElement {
  const s = state!.strings;
  const total = v.steps.length;
  const head = h(
    "div",
    { class: "lines-head" },
    h("div", { class: "row" }, h("span", { class: "label accent" }, s.lineByLine), h("a", { class: "link", onclick: () => post({ type: "list" }) }, `\u2190 ${s.backToList}`)),
    h("div", { class: "symbol big" }, v.symbol),
    v.summary && !v.loading ? h("div", { class: "summary" }, v.summary) : undefined,
  );
  if (total) {
    const seg = h("div", { class: "segments" });
    for (let i = 0; i < total; i++) seg.append(h("span", { class: i <= v.index ? "on" : "" }));
    head.append(seg, h("div", { class: "caption" }, fill(s.step ?? "", v.index + 1, total)));
  }
  const body = h("div", { class: "steps" });
  if (v.loading) {
    body.append(h("div", { class: "card loading" }, h("div", { class: "caption" }, s.loading), h("div", { class: "sk" }), h("div", { class: "sk short" }), h("div", { class: "sk mid" })));
  } else if (v.error) {
    body.append(h("div", { class: "card warn" }, h("div", {}, v.error), h("button", { class: "secondary", onclick: () => post({ type: "lines", id: v.id }) }, s.retry)));
  } else if (!total) {
    body.append(h("div", { class: "empty" }, s.noSteps));
  } else {
    if (v.stale) {
      body.append(h("div", { class: "card warn row" }, h("span", {}, `\u26a0 ${s.stale}`), h("button", { class: "secondary", onclick: () => post({ type: "regenerate", id: v.id }) }, s.regenerate)));
    }
    v.steps.forEach((st, i) => {
      const text = h("div", { class: "text" }, st.text);
      for (const q of st.qa) text.append(h("div", { class: "qa" }, h("div", { class: "q" }, q.question), h("div", { class: "a" }, q.answer)));
      body.append(h("div", { class: `step${i === v.index ? " active" : ""}`, onclick: () => post({ type: "step", index: i }) }, h("span", { class: "where" }, st.label), text));
    });
  }
  const askBox = total && !v.loading ? ask(v) : undefined;
  const foot = h(
    "div",
    { class: "lines-foot" },
    h("button", { class: "secondary", disabled: !total || v.index === 0, onclick: () => post({ type: "step", index: v.index - 1 }) }, `\u2190 ${s.back}`),
    h("button", { class: "primary", disabled: !total || v.index >= total - 1, onclick: () => post({ type: "step", index: v.index + 1 }) }, `${s.next} \u2192`),
  );
  return h("div", { class: "lines" }, head, body, askBox, foot);
}

let draft = ""; // survives re-renders while the user types

function ask(v: LinesView): HTMLElement {
  const s = state!.strings;
  const input = h("input", { class: "ask-input" }) as HTMLInputElement;
  input.placeholder = s.askPlaceholder ?? "";
  input.value = draft;
  input.disabled = !!v.asking;
  input.addEventListener("input", () => (draft = input.value));
  const send = () => {
    const q = input.value.trim();
    if (!q || v.asking) return;
    draft = "";
    post({ type: "ask", question: q });
  };
  input.addEventListener("keydown", (e) => {
    e.stopPropagation(); // arrows move the caret, not the steps
    if (e.key === "Enter") send();
  });
  const box = h(
    "div",
    { class: "ask" },
    h("div", { class: "caption" }, s.askLabel),
    h("div", { class: "ask-row" }, input, h("button", { class: "secondary small", disabled: !!v.asking, onclick: send }, v.asking ? s.asking : s.ask)),
  );
  if (v.askError) box.append(h("div", { class: "test error" }, v.askError));
  return box;
}

function checklist(c: Checklist): HTMLElement {
  const mark = { ok: "\u2713", wait: "\u25cb", fail: "!" };
  const out = h("div", { class: "checklist" }, ...c.items.map((i) => h("div", { class: `check ${i.state}` }, h("span", { class: "check-mark" }, mark[i.state]), h("span", {}, i.label))));
  if (c.hint) out.append(h("div", { class: c.problem ? "check-hint warn-text" : "check-hint" }, c.hint));
  if (c.action) {
    const msg = c.action.message;
    out.append(h("button", { class: "secondary small", onclick: () => post(msg) }, c.action.label));
  }
  return out;
}

function setupRow(r: SetupRow): HTMLElement {
  const row = h(
    "div",
    { class: `setup-row ${r.state ?? ""}` },
    h("span", { class: "setup-label" }, r.label),
    h("div", { class: "setup-value" }, h("div", { class: "setup-main" }, r.value), r.note ? h("div", { class: "meta" }, r.note) : undefined),
  );
  if (r.action) {
    const msg = r.action.message;
    row.append(h("button", { class: "secondary small", onclick: () => post(msg) }, r.action.label));
  }
  if (r.checklist) return h("div", {}, row, checklist(r.checklist));
  return row;
}

let setupOpen: boolean | undefined; // the user's choice wins over the default

function setup(v: SetupView): HTMLElement {
  const s = state!.strings;
  const d = h("details", { class: "setup" });
  d.open = setupOpen ?? v.open;
  d.addEventListener("toggle", () => (setupOpen = d.open));
  d.append(h("summary", { class: "label" }, s.setup));
  const shown = !state!.current && !!state!.checklists?.length; // the empty list above has them
  if (v.error) d.append(h("div", { class: "card warn" }, `\u26a0 ${v.error}`));
  d.append(h("div", { class: "label sub" }, s.agents), ...v.agents.map((r) => setupRow(shown ? { ...r, checklist: undefined } : r)));
  if (v.devPlugin) d.append(h("div", { class: "meta dev" }, v.devPlugin));
  d.append(h("div", { class: "label sub" }, s.settings), ...v.settings.map(setupRow));
  if (v.test) d.append(h("div", { class: `test ${v.test.state}` }, v.test.text));
  d.append(
    h(
      "div",
      { class: "setup-links" },
      h("a", { class: "link", onclick: () => post({ type: "openSettings" }) }, s.openSettings),
      " \u00b7 ",
      h("a", { class: "link", onclick: () => post({ type: "openConfig", scope: "user" }) }, s.userFile),
      " \u00b7 ",
      h("a", { class: "link", onclick: () => post({ type: "openConfig", scope: "project" }) }, s.projectFile),
    ),
  );
  return d;
}

function render(): void {
  if (!state) return;
  const main =
    state.mode === "lines" && state.lines ? lines(state.lines) : state.mode === "trace" && state.trace ? traceMode(state.trace) : state.mode === "quiz" && state.quiz ? quiz(state.quiz) : state.mode === "overview" && state.overview ? overview(state.overview) : state.mode === "history" && state.history ? history(state.history) : list();
  if (state.mode === "list" && state.setup) {
    root.replaceChildren(h("div", { class: "layout" }, h("div", { class: "main" }, main), setup(state.setup)));
  } else {
    root.replaceChildren(main);
  }
  root.querySelector(".step.active, .map-node.current")?.scrollIntoView({ block: "nearest" });
}

window.addEventListener("message", (e: MessageEvent<{ type: string; state?: SidebarState }>) => {
  if (e.data.type === "state" && e.data.state) {
    state = e.data.state;
    render();
  }
});
window.addEventListener("keydown", (e) => {
  if (state?.mode === "quiz" && state.quiz) {
    const i = "abcd".indexOf(e.key.toLowerCase());
    if (i >= 0 && i < state.quiz.choices.length && state.quiz.answer === undefined && !state.quiz.loading) post({ type: "quizAnswer", choice: i });
    if (e.key === "Escape") post({ type: "list" });
    return;
  }
  if ((state?.mode === "overview" || state?.mode === "history") && e.key === "Escape") return post({ type: "list" });
  if (state?.mode !== "lines" || !state.lines) return;
  if (e.key === "ArrowDown" || e.key === "ArrowRight") post({ type: "step", index: Math.min(state.lines.index + 1, state.lines.steps.length - 1) });
  if (e.key === "ArrowUp" || e.key === "ArrowLeft") post({ type: "step", index: Math.max(state.lines.index - 1, 0) });
  if (e.key === "Escape") post({ type: "list" });
});
post({ type: "ready" });
