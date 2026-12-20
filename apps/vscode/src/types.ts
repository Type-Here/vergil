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

export interface Annotation {
  id: string;
  createdAt: string;
  sessionId?: string;
  editId?: string;
  editIds?: string[];
  anchor: Anchor;
  kind: Kind;
  /** Generated on demand by the detail model; absent until then. */
  summary?: string;
  why?: string;
  related?: Related[];
  status: Status;
}

export interface Resolved {
  id: string;
  range: Range;
  state: AnchorState;
}
