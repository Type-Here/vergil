// What the sidebar shows, computed from the data and the modes a frontend
// keeps. Shared by VS Code (in the extension) and JetBrains (in the page).
import {
  type Filter, type LinesView, type Session, type Sharing, type SidebarState, type T,
  emptyChecklists, filterView, historyView, itemState, lineSteps, overviewView, quizView, setupView, sidebarGroups, sidebarStrings, stepView, traceItems, traceView,
} from "./logic";
import type { Annotation, CodeDetail, DetailCheck, History, Overview, Resolved, SetupStatus, Trace, TraceSummary } from "./types";

/** Line-by-line mode of the sidebar. */
export interface LinesMode {
  id: string; // annotation id, or "code:<file>:<line>"
  index: number;
  loading: boolean;
  error?: string;
  code?: CodeDetail; // the explained function, for code ids
  asking?: boolean;
  askError?: string;
}

/** The flow being followed: current step and the path taken so far. */
export interface FlowMode {
  trace: Trace;
  current: string;
  history: string[];
}

/** The annotation asked about and the question shown (index in its quizzes). */
export interface QuizMode {
  id: string;
  index?: number;
  loading: boolean;
  error?: string;
}

export interface OverviewMode {
  kind: Overview["kind"];
  title: string;
  loading: boolean;
  error?: string;
  data?: Overview;
}

/** The line the history was asked about, and the answer. */
export interface HistoryMode {
  file: string;
  line: number;
  loading: boolean;
  error?: string;
  data?: History;
}

export interface StateInput {
  sessions: Session[];
  annotation: (id: string) => Annotation | undefined;
  resolvedOf: (a: Annotation) => Resolved | undefined;
  currentId?: string;
  filter: Filter;
  stepOn: boolean;
  traces: TraceSummary[];
  setup?: SetupStatus;
  detailTest?: DetailCheck | "running";
  /** Development build: how to load the plugin. */
  devPlugin?: string;
  quiz: boolean;
  sharing?: Sharing;
  // At most one mode is on; without any, the list is shown.
  flow?: FlowMode;
  historyMode?: HistoryMode;
  overviewMode?: OverviewMode;
  quizMode?: QuizMode;
  lines?: LinesMode;
}

export function codeId(file: string, line: number): string {
  return `code:${file}:${line}`;
}

export function parseCodeId(id: string): { file: string; line: number } | undefined {
  const m = /^code:(.*):(\d+)$/.exec(id);
  return m ? { file: m[1]!, line: Number(m[2]) } : undefined;
}

export function linesView(m: LinesMode | undefined, input: Pick<StateInput, "annotation" | "resolvedOf">): LinesView | undefined {
  if (!m) return undefined;
  const view = (steps: LinesView["steps"], rest: Pick<LinesView, "symbol" | "summary" | "stale">): LinesView => ({
    id: m.id,
    steps,
    index: Math.min(m.index, Math.max(steps.length - 1, 0)),
    loading: m.loading,
    error: m.error,
    asking: m.asking,
    askError: m.askError,
    ...rest,
  });
  const at = parseCodeId(m.id);
  if (at) {
    const d = m.code;
    return view(d ? lineSteps(d, d.range.startLine) : [], { symbol: d?.symbol || at.file, summary: d?.summary, stale: false });
  }
  const a = input.annotation(m.id);
  if (!a) return undefined;
  const r = input.resolvedOf(a);
  return view(lineSteps(a, (r?.range ?? a.anchor.range).startLine), { symbol: a.anchor.symbol || a.anchor.file, summary: a.summary, stale: !!r?.detailStale });
}

export function sidebarState(input: StateInput, t: T): SidebarState {
  const { sessions, resolvedOf, setup } = input;
  const groups = sidebarGroups(sessions, resolvedOf, input.currentId, t, input.filter);
  const state: SidebarState = {
    step: stepView(input.stepOn, sessions, input.currentId, t),
    mode: "list", current: groups[0], earlier: groups.slice(1), strings: sidebarStrings(t), traces: traceItems(input.traces, t),
    connected: !!setup?.agents.some((a) => a.connected) || !!input.devPlugin,
    filters: sessions.length ? filterView(sessions, resolvedOf, input.filter, t) : undefined,
    checklists: setup && emptyChecklists(setup, t),
  };
  if (input.flow) {
    state.mode = "trace";
    state.trace = traceView(input.flow.trace, input.flow.current, input.flow.history, t);
    return state;
  }
  if (input.historyMode) {
    state.mode = "history";
    state.history = historyView(input.historyMode, input.annotation, t);
    return state;
  }
  if (input.overviewMode) {
    state.mode = "overview";
    state.overview = overviewView(input.overviewMode, (id) => {
      const a = input.annotation(id);
      return a && itemState(a, resolvedOf(a), false);
    }, t);
    return state;
  }
  if (input.quizMode) {
    const a = input.annotation(input.quizMode.id);
    if (a) {
      state.mode = "quiz";
      state.quiz = quizView(a, input.quizMode, !!resolvedOf(a)?.quizStale, t);
      return state;
    }
  }
  if (setup) state.setup = setupView(setup, t, { test: input.detailTest, devPlugin: input.devPlugin, step: input.stepOn, quiz: input.quiz, sharing: input.sharing });
  const v = linesView(input.lines, input);
  if (v) {
    state.mode = "lines";
    state.lines = v;
  }
  return state;
}
