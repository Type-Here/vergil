// UI-independent logic, unit-tested with `bun test`.
import type { Annotation, AnchorState, Kind } from "./types";

export interface Session {
  id: string;
  annotations: Annotation[]; // oldest first
  startedAt: string;
}

/** Groups annotations by Claude session, newest session first. */
export function groupSessions(all: Annotation[]): Session[] {
  const byId = new Map<string, Annotation[]>();
  for (const a of all) {
    const key = a.sessionId ?? "";
    const list = byId.get(key) ?? [];
    list.push(a);
    byId.set(key, list);
  }
  const sessions: Session[] = [];
  for (const [id, list] of byId) {
    list.sort((x, y) => x.id.localeCompare(y.id));
    sessions.push({ id, annotations: list, startedAt: list[0]?.createdAt ?? "" });
  }
  return sessions.sort((x, y) => y.startedAt.localeCompare(x.startedAt));
}

export function progress(s: Session): { approved: number; total: number } {
  return { approved: s.annotations.filter((a) => a.status === "approved").length, total: s.annotations.length };
}

/**
 * Next annotation to look at after `currentId` in the same session: the first
 * not-approved one after it, wrapping around. Without a current one, the first
 * not-approved annotation of the newest session.
 */
export function nextAnnotation(sessions: Session[], currentId?: string): Annotation | undefined {
  const session = (currentId && sessions.find((s) => s.annotations.some((a) => a.id === currentId))) || sessions[0];
  if (!session) return undefined;
  const list = session.annotations;
  const start = currentId ? list.findIndex((a) => a.id === currentId) + 1 : 0;
  for (let i = 0; i < list.length; i++) {
    const a = list[(start + i) % list.length]!;
    if (a.status !== "approved" && a.id !== currentId) return a;
  }
  return undefined;
}

export function positionInSession(sessions: Session[], id: string): { index: number; total: number } | undefined {
  for (const s of sessions) {
    const i = s.annotations.findIndex((a) => a.id === id);
    if (i >= 0) return { index: i + 1, total: s.annotations.length };
  }
  return undefined;
}

const kindLabel: Record<Kind, string> = { added: "Added", modified: "Modified", removed: "Removed" };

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

/** Markdown body of the explanation popover (a comment thread). */
export function explanationMarkdown(
  a: Annotation,
  opts: { state: AnchorState; range: { startLine: number; endLine: number }; position?: { index: number; total: number } },
): string {
  const parts: string[] = [];
  const where = `lines ${opts.range.startLine}-${opts.range.endLine}`;
  const pos = opts.position ? ` \u00b7 change ${opts.position.index} of ${opts.position.total}` : "";
  parts.push(`**${kindLabel[a.kind]}** ${code(a.anchor.symbol ?? a.anchor.file)} \u00b7 ${where}${pos}`);
  if (opts.state !== "aligned") {
    parts.push(
      opts.state === "changed"
        ? "$(warning) The code changed after this explanation; it may no longer be accurate."
        : "$(warning) The explained code can no longer be found in this file.",
    );
  }
  if (a.summary) parts.push(escapeMd(a.summary));
  if (a.why) parts.push(`**Why** ${escapeMd(a.why)}`);
  if (a.lineByLine?.length) {
    const notes = a.lineByLine.map(({ lines: [s, e], text }) => {
      const from = opts.range.startLine + s - 1;
      const to = opts.range.startLine + e - 1;
      return `- \`${from === to ? from : `${from}-${to}`}\` ${escapeMd(text)}`;
    });
    parts.push(`**Line by line**\n\n${notes.join("\n")}`);
  }
  if (a.related?.length) {
    const links = a.related.map((r) => {
      const loc = r.file ? ` (${escapeMd(r.file)}${r.line ? `:${r.line}` : ""})` : "";
      return `[${escapeMd(r.relation)} ${code(r.symbol)}${loc}](${commandUri("vergil.goToSymbol", r.symbol, r.file ?? "", r.line ?? 0)})`;
    });
    parts.push(`**Related** ${links.join(" \u00b7 ")}`);
  }
  const detail = a.detail
    ? `[$(refresh) Explain again](${commandUri("vergil.detail", a.id)})`
    : `[$(sparkle) Explain in detail](${commandUri("vergil.detail", a.id)})`;
  const actions =
    a.status === "approved"
      ? [`$(pass-filled) Approved`, `[Undo](${commandUri("vergil.unapprove", a.id)})`, detail, `[Next $(arrow-right)](${commandUri("vergil.next", a.id)})`]
      : [`[$(check) I have read it, approve](${commandUri("vergil.approve", a.id)})`, detail, `[Next $(arrow-right)](${commandUri("vergil.next", a.id)})`];
  parts.push("---", actions.join(" \u00b7 "));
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
