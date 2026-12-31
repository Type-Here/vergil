// Mirrors internal/model and internal/rpc of the Go backend.
// TODO: generate from the JSON Schema once schema/ exists.

export interface Range {
  startLine: number; // 1-based, inclusive
  endLine: number;
}

export interface Anchor {
  file: string;
  symbol?: string;
  range: Range;
  contentHash?: string;
  snippet?: string;
}

export type Kind = "added" | "modified" | "removed";
export type Status = "pending" | "read" | "approved" | "changes";
export type AnchorState = "aligned" | "changed" | "lost";

export interface Related {
  symbol: string;
  file?: string;
  line?: number;
  relation: string;
}

export interface LineNote {
  /** Lines relative to the block: [1, 1] is its first line. */
  lines: [number, number];
  text: string;
}

/** A question asked in the line-by-line mode; lines relative to the block. */
export interface QA {
  lines: [number, number];
  question: string;
  answer: string;
  model: string;
  at: string;
}

export interface DetailInfo {
  generatedAt: string;
  model: string;
  contentHash: string;
}

/** A comprehension question on a block; lines relative to the block. */
export interface Quiz {
  question: string;
  choices: string[];
  answer: number;
  explanation: string;
  lines?: [number, number];
  chosen?: number;
  model: string;
  at: string;
  contentHash: string;
}

export interface Annotation {
  id: string;
  createdAt: string;
  sessionId?: string;
  promptId?: string;
  editId?: string;
  editIds?: string[];
  anchor: Anchor;
  kind: Kind;
  /** Generated on demand by the detail model; absent until then. */
  summary?: string;
  why?: string;
  /** What to check in the block (at most two), explained by `check`. */
  tags?: Tag[];
  check?: string;
  priority?: Priority;
  /** Why `why` is empty: Vergil recorded the change itself. */
  skipped?: Skipped;
  related?: Related[];
  language?: string;
  lineByLine?: LineNote[] | null;
  detail?: DetailInfo;
  qa?: QA[];
  status: Status;
  approvedAt?: string;
  approvedBy?: string;
  quizzes?: Quiz[];
  /** The correction the user asked for, with status "changes". */
  feedback?: string;
}

export type Tag = "assumption" | "edge-case" | "security" | "behavior-change" | "tradeoff" | "incomplete";
/** Computed by the backend: tagged, removed or large blocks are high, obvious ones low. */
export type Priority = "high" | "normal" | "low";

export type Skipped = "trivial" | "agent" | "off" | "ignored";

/** Which changes the agent explains (setting "explanations"). */
export type ExplanationLevel = "always" | "essential" | "off";

export interface Resolved {
  id: string;
  range: Range;
  state: AnchorState;
  /** The on-demand detail explains a different version of the block. */
  detailStale?: boolean;
  quizStale?: boolean;
}

/** A user request, recorded by the UserPromptSubmit hook. */
export interface Prompt {
  id: string;
  sessionId: string;
  text: string;
  timestamp: string;
}

/** setup/status: how Vergil is set up for this project. */
export interface SetupAgent {
  id: "claude" | "codex";
  name: string;
  cli: boolean;
  connected: boolean;
  version?: string;
  needsApproval?: boolean;
  /** Where the agent last ran, when it is not this system (e.g. WSL). */
  os?: string;
  /** The chain from the plugin to the first explanation; none without the plugin. */
  steps?: SetupStep[];
  problem?: SetupProblem;
}

export interface SetupStep {
  id: "plugin" | "hook" | "mcp" | "explained";
  state: "ok" | "wait" | "fail";
  at?: string;
}

export type SetupProblem = "hooksSilent" | "mcpSilent" | "notExplained" | "pluginOld" | "extensionOld";

export interface SetupSetting {
  value: string;
  source: "default" | "user file" | "project file" | "environment";
}

export interface SetupStatus {
  version: string;
  root: string;
  language: SetupSetting;
  explanations: SetupSetting;
  whysToAgent?: SetupSetting;
  detailProvider: SetupSetting;
  detailModel: SetupSetting;
  userFile: string;
  projectFile: string;
  configError?: string;
  agents: SetupAgent[];
}

/** setup/testDetail */
export interface DetailCheck {
  ok: boolean;
  model?: string;
  millis: number;
  error?: string;
}

/** symbols/explain: the detail of code no annotation covers. */
export interface CodeDetail {
  symbol: string;
  file: string;
  range: Range;
  summary: string;
  lineByLine?: LineNote[] | null;
  model: string;
  cached: boolean;
  /** Questions asked in this session (not stored). */
  qa?: QA[];
}

/** overview/request and overview/file: several blocks explained together. */
export interface OverviewItem {
  symbol: string;
  file: string;
  /** Current first line; 0 for removed code. */
  line: number;
  role: string;
  annotationId?: string;
  kind?: Kind;
}

export interface Overview {
  kind: "request" | "file" | "class";
  title: string;
  file?: string;
  summary: string;
  /** In reading order. */
  items: OverviewItem[];
  model: string;
  cached: boolean;
}

/** traces/list */
export interface TraceSummary {
  /** traces/import: the tour was already among the saved flows. */
  existing?: boolean;
  id: string;
  title: string;
  query?: string;
  createdAt: string;
  source: "agent" | "codetour";
  steps: number;
  branches: number;
  unverified: number;
}

export interface TraceNext {
  to: string;
  condition?: string;
}

/** A step of traces/get, with its current position. */
export interface TraceStep {
  id: string;
  anchor: Anchor;
  text: string;
  next?: TraceNext[];
  verified: boolean;
  range: Range;
  state: AnchorState;
  markLines?: { line: number; label: string }[];
}

export interface Trace {
  id: string;
  title: string;
  query?: string;
  source: string;
  entry: string;
  steps: TraceStep[];
}

/** history/at: every explanation about a line, newest first. */
export interface HistoryEntry {
  annotation: Annotation;
  range: Range;
  state: AnchorState;
  /** What the user had asked; unknown for explanations made on another computer. */
  request?: string;
}

export interface History {
  file: string;
  line: number;
  symbol?: string;
  entries: HistoryEntry[];
}
