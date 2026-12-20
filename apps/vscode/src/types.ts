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
export type Status = "pending" | "read" | "approved";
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

export interface DetailInfo {
  generatedAt: string;
  model: string;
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
  related?: Related[];
  language?: string;
  lineByLine?: LineNote[] | null;
  detail?: DetailInfo;
  status: Status;
}

export interface Resolved {
  id: string;
  range: Range;
  state: AnchorState;
  /** The on-demand detail explains a different version of the block. */
  detailStale?: boolean;
}

/** A user request, recorded by the UserPromptSubmit hook. */
export interface Prompt {
  id: string;
  sessionId: string;
  text: string;
  timestamp: string;
}
