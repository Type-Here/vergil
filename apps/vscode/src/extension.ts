// Vergil for VS Code: a thin frontend over the `vergil serve` backend.
import { execFile } from "node:child_process";
import * as fs from "node:fs";
import * as os from "node:os";
import * as path from "node:path";
import * as vscode from "vscode";
import { runTrace } from "./agent";
import { Backend, findBackend, seedSharedBinary } from "./backend";
import {
  claudeInstallCommand,
  codexInstallCommand,
  explanationMarkdown,
  groupSessions,
  lineSteps,
  nextAnnotation,
  parseVersion,
  previousAnnotation,
  positionInSession,
  settingsEnv,
  emptyChecklists,
  bulkApproval,
  filterView,
  tagLabel,
  type Filter,
  setupView,
  updateCommand,
  sidebarGroups,
  sidebarStrings,
  traceCardMarkdown,
  traceCommand,
  requestMarkdown,
  vergilSharing,
  withVergilSharing,
  currentQuiz,
  quizView,
  awaiting,
  stepView,
  traceItems,
  traceMap,
  traceNumbers,
  traceView,
  type LinesView,
  type Session,
  type SidebarState,
  type WebviewMessage,
  withCodexApproval,
  withVergilIgnored,
  explanationLevelLabel,
  overviewView,
  historyView,
  itemState,
} from "./logic";
import { Sidebar } from "./sidebar";
import type { Sharing } from "./logic";
import type { History, Annotation, CodeDetail, DetailCheck, ExplanationLevel, Overview, Prompt, Related, Resolved, SetupStatus, Status, Trace, TraceSummary } from "./types";

const t = vscode.l10n.t;
const ENABLED_COMMANDS = [
  "vergil.approve", "vergil.unapprove", "vergil.next", "vergil.goToSymbol", "vergil.detail", "vergil.lines", "vergil.explainAt",
  "vergil.traceStep", "vergil.exportTrace", "vergil.requestChanges", "vergil.quiz",
];

/** "Quiz me" in the explanation cards (setting vergil.quiz). */
function quizEnabled(): boolean {
  return vscode.workspace.getConfiguration("vergil").get<boolean>("quiz", false);
}

function debounce<A extends unknown[]>(fn: (...a: A) => void, ms: number): (...a: A) => void {
  let timer: NodeJS.Timeout | undefined;
  return (...a: A) => {
    clearTimeout(timer);
    timer = setTimeout(() => fn(...a), ms);
  };
}

function toVsRange(r: { startLine: number; endLine: number }): vscode.Range {
  return new vscode.Range(r.startLine - 1, 0, r.endLine - 1, Number.MAX_SAFE_INTEGER);
}

function message(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

/** Line-by-line mode of the sidebar. */
interface LinesMode {
  id: string; // annotation id, or "code:<file>:<line>"
  index: number;
  loading: boolean;
  error?: string;
  code?: CodeDetail; // the explained function, for code ids
  asking?: boolean;
  askError?: string;
}

function codeId(file: string, line: number): string {
  return `code:${file}:${line}`;
}

function parseCodeId(id: string): { file: string; line: number } | undefined {
  const m = /^code:(.*):(\d+)$/.exec(id);
  return m ? { file: m[1]!, line: Number(m[2]) } : undefined;
}

class Vergil implements vscode.CodeLensProvider {
  private annotations = new Map<string, Annotation>();
  private prompts: Prompt[] = [];
  private sessions: Session[] = [];
  /** Resolved positions per project-relative file. */
  private resolved = new Map<string, Map<string, Resolved>>();
  private threads = new Map<string, vscode.CommentThread>();
  /** Go to links computed by the backend, by annotation id. */
  private related = new Map<string, Related[]>();
  private currentId: string | undefined;
  private lines: LinesMode | undefined;
  private setup: SetupStatus | undefined;
  private detailTest: DetailCheck | "running" | undefined;
  private traces: TraceSummary[] = [];
  /** The flow being followed: current step and the path taken so far. */
  private flow: { trace: Trace; current: string; history: string[] } | undefined;
  private writingFlow = false;
  /** Quiz mode: the annotation and the question shown (index in its quizzes). */
  private quizMode: { id: string; index?: number; loading: boolean; error?: string } | undefined;
  /** The overview mode: what it explains, and the answer once it arrives. */
  private overviewMode:
    | { source: { kind: "request"; id: string } | { kind: "file"; file: string; line: number }; kind: Overview["kind"]; title: string; loading: boolean; error?: string; data?: Overview }
    | undefined;
  /** The history mode: the line it was asked about, and the answer. */
  private historyMode: { file: string; line: number; loading: boolean; error?: string; data?: History } | undefined;
  private stepOn = false;
  private filter: Filter = "all";
  /** Explanations already on screen or known at startup: step mode opens only new ones. */
  private seen: Set<string> | undefined;
  private flowThread: vscode.CommentThread | undefined;
  private readonly flowComments = vscode.comments.createCommentController("vergil.flow", "Vergil flow");
  private readonly badgeDeco = vscode.window.createTextEditorDecorationType({
    after: { color: new vscode.ThemeColor("vergil.accent"), margin: "0 0 0 1.5em", fontStyle: "normal" },
  });
  readonly sidebar: Sidebar;

  private readonly lensesChanged = new vscode.EventEmitter<void>();
  readonly onDidChangeCodeLenses = this.lensesChanged.event;

  private readonly comments = vscode.comments.createCommentController("vergil", "Vergil");
  private readonly status = vscode.window.createStatusBarItem(vscode.StatusBarAlignment.Right, 100);
  private readonly openDeco = vscode.window.createTextEditorDecorationType({
    isWholeLine: true,
    backgroundColor: new vscode.ThemeColor("vergil.changedBlockBackground"),
    borderStyle: "solid",
    borderWidth: "0 0 0 3px",
    borderColor: new vscode.ThemeColor("vergil.accent"),
    overviewRulerColor: new vscode.ThemeColor("vergil.accent"),
    overviewRulerLane: vscode.OverviewRulerLane.Left,
  });
  private readonly staleDeco = vscode.window.createTextEditorDecorationType({
    isWholeLine: true,
    borderStyle: "dashed",
    borderWidth: "0 0 0 3px",
    borderColor: new vscode.ThemeColor("vergil.stale"),
    overviewRulerColor: new vscode.ThemeColor("vergil.stale"),
    overviewRulerLane: vscode.OverviewRulerLane.Left,
  });
  /** The lines of the current line-by-line step. */
  private readonly stepDeco = vscode.window.createTextEditorDecorationType({
    isWholeLine: true,
    backgroundColor: new vscode.ThemeColor("vergil.stepBackground"),
    borderStyle: "solid",
    borderWidth: "0 0 0 3px",
    borderColor: new vscode.ThemeColor("vergil.accent"),
  });

  constructor(
    private readonly root: string,
    private readonly backend: Backend,
    private readonly extensionUri: vscode.Uri,
    private readonly log: vscode.OutputChannel,
    private readonly binary: string,
  ) {
    this.status.command = "vergil.next";
    this.sidebar = new Sidebar(extensionUri, (m) => void this.onSidebar(m));
  }

  // ---- data -------------------------------------------------------------

  relPath(uri: vscode.Uri): string | undefined {
    if (uri.scheme !== "file") return undefined;
    const rel = path.relative(this.root, uri.fsPath);
    if (rel.startsWith("..") || path.isAbsolute(rel)) return undefined;
    return rel.split(path.sep).join("/");
  }

  private absUri(rel: string): vscode.Uri {
    return vscode.Uri.file(path.join(this.root, ...rel.split("/")));
  }

  private regroup(): void {
    this.sessions = groupSessions([...this.annotations.values()], this.prompts);
  }

  async refreshAll(): Promise<void> {
    try {
      const [list, prompts] = await Promise.all([this.backend.list(), this.backend.prompts().catch(() => [] as Prompt[])]);
      this.annotations = new Map(list.map((a) => [a.id, a]));
      this.prompts = prompts;
      this.regroup();
    } catch (e) {
      this.log.appendLine(`list failed: ${message(e)}`);
      return;
    }
    for (const [id, thread] of this.threads) {
      if (!this.annotations.has(id)) {
        thread.dispose();
        this.threads.delete(id);
      }
    }
    if (this.lines && !this.annotations.has(this.lines.id)) this.lines = undefined;
    if (this.quizMode && !this.annotations.has(this.quizMode.id)) this.quizMode = undefined;
    const docs = new Set(vscode.window.visibleTextEditors.map((e) => e.document));
    for (const doc of vscode.workspace.textDocuments) docs.add(doc);
    await Promise.all([...docs].map((d) => this.resolveDocument(d)));
    if (this.filter === "stale") await this.resolveClosed();
    await this.refreshTraces();
    await this.refreshSetup();
    await this.openNewStep();
  }

  /** Step mode: brings the change the agent has just made on screen. */
  private async openNewStep(): Promise<void> {
    try {
      this.stepOn = (await this.backend.stepMode()).enabled;
    } catch (e) {
      this.log.appendLine(`step mode failed: ${message(e)}`);
    }
    // An explanation written again after a correction keeps its id.
    const key = (a: Annotation) => `${a.id} ${a.createdAt}`;
    const seen = this.seen;
    this.seen = new Set([...this.annotations.values()].map(key));
    const fresh = seen && this.stepOn ? awaiting(this.sessions).find((a) => !seen.has(key(a))) : undefined;
    if (fresh) {
      this.lines = undefined;
      this.closeFlow();
      // The user may be typing elsewhere, in the agent's terminal for example.
      await this.reveal(fresh.id, true);
    } else this.updateViews();
  }

  /** Draws the cards again, after a setting that changes them. */
  async rerender(): Promise<void> {
    for (const doc of vscode.workspace.textDocuments) await this.resolveDocument(doc);
    this.updateViews();
  }

  /** Opens the explanations of a request as a Markdown document, and copies them. */
  /** Explains the changes of a request together, in the overview mode. */
  async requestOverview(id?: string): Promise<void> {
    let s = this.sessions.find((x) => x.id === id);
    if (!s) {
      const pick = await vscode.window.showQuickPick(
        this.sessions.map((x) => ({ label: x.title || x.startedAt, description: t("{0} changes", x.annotations.length), id: x.id })),
        { title: t("Overview of the request") },
      );
      s = pick && this.sessions.find((x) => x.id === pick.id);
    }
    if (!s) return;
    this.overviewMode = { source: { kind: "request", id: s.id }, kind: "request", title: s.title || t("Changes of {0}", s.startedAt ? new Date(s.startedAt).toLocaleString() : ""), loading: true };
    return this.loadOverview(false);
  }

  /** Explains the class or type at the cursor, or the whole file (line 0). */
  async fileOverview(uri?: vscode.Uri, atCursor = true): Promise<void> {
    const editor = vscode.window.activeTextEditor;
    const target = uri ?? editor?.document.uri;
    const file = target && this.relPath(target);
    if (!target || !file) {
      void vscode.window.showInformationMessage(t("Vergil: open a file of this project first."));
      return;
    }
    const line = atCursor && editor && editor.document.uri.toString() === target.toString() ? editor.selection.active.line + 1 : 0;
    this.overviewMode = { source: { kind: "file", file, line }, kind: "file", title: file, loading: true };
    return this.loadOverview(false);
  }

  private async loadOverview(regenerate: boolean): Promise<void> {
    const m = this.overviewMode;
    if (!m) return;
    this.lines = undefined;
    this.quizMode = undefined;
    this.historyMode = undefined;
    this.closeFlow();
    m.loading = true;
    m.error = undefined;
    this.sidebar.show();
    this.updateViews();
    const src = m.source;
    try {
      let data: Overview;
      if (src.kind === "request") {
        const s = this.sessions.find((x) => x.id === src.id);
        if (!s) throw new Error(t("this request has no explanations"));
        data = await this.backend.requestOverview(s.annotations.map((a) => a.id), regenerate);
      } else {
        const doc = await vscode.workspace.openTextDocument(this.absUri(src.file));
        data = await this.backend.fileOverview(src.file, doc.getText(), src.line, regenerate);
      }
      if (this.overviewMode === m) Object.assign(m, { loading: false, data, kind: data.kind });
    } catch (err) {
      this.log.appendLine(`overview: ${message(err)}`);
      if (this.overviewMode === m) Object.assign(m, { loading: false, error: message(err) });
    }
    this.updateViews();
  }

  /** Opens an item of the overview: its explanation if it has one, else the code. */
  private async openOverviewItem(index: number): Promise<void> {
    const it = this.overviewMode?.data?.items[index];
    if (!it) return;
    if (it.annotationId && this.annotations.has(it.annotationId)) return this.reveal(it.annotationId);
    if (it.line > 0) return this.goToSymbol(it.symbol, it.file, it.line);
  }

  async exportRequest(id?: string): Promise<void> {
    let s = this.sessions.find((x) => x.id === id);
    if (!s) {
      const pick = await vscode.window.showQuickPick(
        this.sessions.map((x) => ({ label: x.title || x.startedAt, description: t("{0} changes", x.annotations.length), id: x.id })),
        { title: t("Export to Markdown") },
      );
      s = pick && this.sessions.find((x) => x.id === pick.id);
    }
    if (!s) return;
    const md = requestMarkdown(s, (a) => this.resolvedOf(a)?.range ?? a.anchor.range, t);
    await vscode.env.clipboard.writeText(md);
    await vscode.window.showTextDocument(await vscode.workspace.openTextDocument({ language: "markdown", content: md }), { preview: false });
    void vscode.window.showInformationMessage(t("Vergil: the explanations are copied, ready for a pull request description."));
  }

  private gitignorePath(): string | undefined {
    return fs.existsSync(path.join(this.root, ".git")) ? path.join(this.root, ".gitignore") : undefined;
  }

  private sharing(): Sharing | undefined {
    const file = this.gitignorePath();
    if (!file) return undefined;
    return vergilSharing(fs.existsSync(file) ? fs.readFileSync(file, "utf8") : undefined);
  }

  async setSharing(shared: boolean): Promise<void> {
    const file = this.gitignorePath();
    if (!file) return;
    if (shared) {
      const yes = t("Share");
      const msg = t("Share the explanations and flows of this project with git? They are committed with your code; your requests, raw edits and caches stay on this computer.");
      if ((await vscode.window.showWarningMessage(msg, { modal: true }, yes)) !== yes) return;
    }
    const current = fs.existsSync(file) ? fs.readFileSync(file, "utf8") : undefined;
    fs.writeFileSync(file, withVergilSharing(current, shared));
    this.updateViews();
    void vscode.window.showInformationMessage(
      shared ? t("Vergil: .gitignore updated. Commit .vergil/annotations and .vergil/traces to share them.") : t("Vergil: .gitignore updated. Explanations stay on this computer."),
    );
  }

  async setStepMode(on: boolean): Promise<void> {
    try {
      this.stepOn = (await this.backend.setStepMode(on)).enabled;
    } catch (e) {
      void vscode.window.showErrorMessage(t("Vergil: could not change the step mode ({0})", message(e)));
    }
    for (const doc of vscode.workspace.textDocuments) await this.resolveDocument(doc); // the cards' buttons change
    this.updateViews();
  }

  async toggleStepMode(): Promise<void> {
    await this.setStepMode(!this.stepOn);
    void vscode.window.showInformationMessage(
      this.stepOn ? t("Vergil: step mode on. The agent stops after each change until you approve it.") : t("Vergil: step mode off."),
    );
  }

  async requestChanges(arg?: unknown): Promise<void> {
    const id = this.requireId(arg);
    const a = id && this.annotations.get(id);
    if (!id || !a) return;
    if (!this.stepOn || a !== awaiting(this.sessions).find((x) => x.id === id)) {
      void vscode.window.showInformationMessage(t("Vergil: corrections reach the agent only in step mode, for the changes it is waiting on."));
      return;
    }
    const text = await vscode.window.showInputBox({
      title: t("Ask for a correction"),
      prompt: t("What should the agent change in {0}? It gets your message right away.", a.anchor.symbol || a.anchor.file),
      placeHolder: t("e.g. use a constant instead of the number"),
      ignoreFocusOut: true,
    });
    if (text?.trim()) await this.setStatus(id, "changes", text);
  }

  async refreshTraces(): Promise<void> {
    try {
      this.traces = await this.backend.traces();
    } catch (e) {
      this.log.appendLine(`traces failed: ${message(e)}`);
    }
    if (this.flow && !this.traces.some((x) => x.id === this.flow!.trace.id)) this.closeFlow();
    this.updateViews();
  }

  /** Lets the user choose which changes the agent explains. */
  async chooseExplanations(): Promise<void> {
    const current = this.setup?.explanations.value ?? "always";
    const items: (vscode.QuickPickItem & { level: ExplanationLevel })[] = [
      { level: "always", label: explanationLevelLabel("always", t), detail: t("The agent explains every change, imports included.") },
      {
        level: "essential",
        label: explanationLevelLabel("essential", t),
        detail: t("Vergil skips imports, comments and spacing; the agent skips what it judges obvious. Fewer tokens."),
      },
      { level: "off", label: explanationLevelLabel("off", t), detail: t("No explanations: you still see every changed block, with line by line on demand.") },
    ];
    for (const i of items) if (i.level === current) i.description = t("current");
    const pick = await vscode.window.showQuickPick(items, { title: t("Vergil: which changes should the agent explain?") });
    if (!pick || pick.level === current) return;
    try {
      await this.backend.setExplanations(pick.level);
    } catch (e) {
      void vscode.window.showErrorMessage(t("Vergil: could not change the explanation level ({0})", message(e)));
    }
    await this.refreshSetup();
    if (this.setup && this.setup.explanations.value !== pick.level) {
      void vscode.window.showWarningMessage(t("Vergil: the explanation level is also set in the environment, which takes precedence."));
    }
  }

  /** Whether the agent gets the approved whys of the code it edits. */
  private async setWhysToAgent(on: boolean): Promise<void> {
    try {
      await this.backend.setWhysToAgent(on);
    } catch (e) {
      void vscode.window.showErrorMessage(t("Vergil: could not change the setting ({0})", message(e)));
      return;
    }
    await this.refreshSetup();
    if (on) void vscode.window.showInformationMessage(t("Vergil: on from the next edit. Restart the agent to give it the why tool too."));
  }

  private connectPoll: ReturnType<typeof setInterval> | undefined;

  /**
   * The install runs in a terminal after connectAgent returns, and VS Code
   * keeps the focus meanwhile: reads setup/status every few seconds until an
   * agent new to it is connected, for at most three minutes.
   */
  async watchConnect(): Promise<void> {
    await this.refreshSetup();
    const before = new Set(this.setup?.agents.filter((a) => a.connected).map((a) => a.id));
    this.pollSetup((st) => st.agents.some((a) => a.connected && !before.has(a.id)));
  }

  /** Updates the plugin of an agent in a visible terminal. */
  updatePlugin(agent: "claude" | "codex"): void {
    const terminal = vscode.window.createTerminal({ name: t("Vergil: update the plugin"), cwd: this.root });
    terminal.show();
    terminal.sendText(updateCommand(agent));
    this.pollSetup((st) => !st.agents.some((a) => a.id === agent && a.problem === "pluginOld"));
  }

  private pollSetup(finished: (st: SetupStatus) => boolean): void {
    if (this.connectPoll) clearInterval(this.connectPoll);
    const until = Date.now() + 3 * 60_000;
    this.connectPoll = setInterval(() => {
      void this.refreshSetup().then(() => {
        const done = this.setup && finished(this.setup);
        if ((done || Date.now() > until) && this.connectPoll) {
          clearInterval(this.connectPoll);
          this.connectPoll = undefined;
        }
      });
    }, 3000);
  }

  /** Reads setup/status again (agents connected, effective settings). */
  async refreshSetup(): Promise<void> {
    try {
      this.setup = await this.backend.setupStatus();
    } catch (e) {
      this.log.appendLine(`setup status failed: ${message(e)}`);
    }
    this.updateViews();
  }

  /** Development layout: the plugin comes from plugin/ next to the binary. */
  private devPluginDir(): string | undefined {
    const parts = this.binary.split(/[\\/]/);
    const i = parts.lastIndexOf("build");
    if (i < 1 || parts[i - 1] !== "plugin") return undefined;
    return parts.slice(0, i).join(path.sep);
  }

  private devPlugin(): string | undefined {
    const dir = this.devPluginDir();
    return dir && t("Development build: start Claude Code with claude --plugin-dir {0}", dir);
  }

  async resolveDocument(doc: vscode.TextDocument): Promise<void> {
    const rel = this.relPath(doc.uri);
    if (!rel) return;
    const forFile = [...this.annotations.values()].filter((a) => a.anchor.file === rel);
    if (forFile.length === 0) {
      if (this.resolved.delete(rel)) this.render(rel, doc);
      return;
    }
    try {
      const res = await this.backend.resolve(rel, doc.getText());
      this.resolved.set(rel, new Map(res.map((r) => [r.id, r])));
    } catch (e) {
      this.log.appendLine(`resolve ${rel} failed: ${message(e)}`);
      return;
    }
    this.render(rel, doc);
    if (this.lines && this.annotations.get(this.lines.id)?.anchor.file === rel) this.updateViews();
    void this.loadRelated(rel, doc);
  }

  /** Asks the backend for the Go to links of a file's blocks (indexes the project the first time). */
  private async loadRelated(rel: string, doc: vscode.TextDocument): Promise<void> {
    try {
      const byId = await this.backend.related(rel, doc.getText());
      for (const a of this.annotations.values()) if (a.anchor.file === rel) this.related.delete(a.id);
      for (const [id, list] of Object.entries(byId)) this.related.set(id, list);
      this.render(rel, doc);
    } catch (e) {
      this.log.appendLine(`related ${rel} failed: ${message(e)}`);
    }
  }

  private resolvedOf(a: Annotation): Resolved | undefined {
    return this.resolved.get(a.anchor.file)?.get(a.id);
  }

  // ---- rendering --------------------------------------------------------

  private render(rel: string, doc: vscode.TextDocument): void {
    const res = this.resolved.get(rel) ?? new Map<string, Resolved>();
    const open: vscode.Range[] = [];
    const stale: vscode.Range[] = [];
    for (const a of this.annotations.values()) {
      if (a.anchor.file !== rel) continue;
      const r = res.get(a.id);
      if (!r || r.state === "lost") {
        this.threads.get(a.id)?.dispose();
        this.threads.delete(a.id);
        continue;
      }
      const range = toVsRange(r.range);
      if (r.state === "changed") stale.push(range);
      else if (a.status !== "approved") open.push(range);
      this.syncThread(a, r, doc.uri);
    }
    for (const editor of vscode.window.visibleTextEditors) {
      if (editor.document === doc) {
        editor.setDecorations(this.openDeco, open);
        editor.setDecorations(this.staleDeco, stale);
      }
    }
    this.lensesChanged.fire();
  }

  private syncThread(a: Annotation, r: Resolved, uri: vscode.Uri): void {
    const body = new vscode.MarkdownString(
      explanationMarkdown(a, {
        state: r.state,
        range: r.range,
        position: positionInSession(this.sessions, a.id),
        detailStale: r.detailStale,
        related: this.related.get(a.id),
        step: this.stepOn && awaiting(this.sessions).includes(a),
        quiz: quizEnabled(),
        t,
      }),
      true,
    );
    body.isTrusted = { enabledCommands: ENABLED_COMMANDS };
    body.supportHtml = true;
    // Comment menus pass this object back to the command: vergilId names the explanation.
    const comment: vscode.Comment & { vergilId: string } = {
      vergilId: a.id,
      body,
      mode: vscode.CommentMode.Preview,
      author: { name: "Vergil", iconPath: vscode.Uri.joinPath(this.extensionUri, "media", "vergil.svg") },
      contextValue: a.status,
    };
    const range = toVsRange(r.range);
    let thread = this.threads.get(a.id);
    if (!thread || thread.uri.toString() !== uri.toString()) {
      thread?.dispose();
      thread = this.comments.createCommentThread(uri, range, [comment]);
      thread.canReply = false;
      thread.collapsibleState =
        a.id === this.currentId ? vscode.CommentThreadCollapsibleState.Expanded : vscode.CommentThreadCollapsibleState.Collapsed;
      this.threads.set(a.id, thread);
    } else {
      thread.range = range;
      thread.comments = [comment];
    }
    thread.label = a.status === "approved" ? t("Vergil \u00b7 approved") : "Vergil";
  }

  private updateViews(): void {
    void vscode.commands.executeCommand("setContext", "vergil.linesMode", !!this.lines);
    this.updateStatus();
    this.sidebar.update(this.sidebarState());
    this.highlightStep();
  }

  private sidebarState(): SidebarState {
    const groups = sidebarGroups(this.sessions, (a) => this.resolvedOf(a), this.currentId, t, this.filter);
    const state: SidebarState = {
      step: stepView(this.stepOn, this.sessions, this.currentId, t),
      mode: "list", current: groups[0], earlier: groups.slice(1), strings: sidebarStrings(t), traces: traceItems(this.traces, t),
      connected: !!this.setup?.agents.some((a) => a.connected) || !!this.devPluginDir(),
      filters: this.annotations.size ? filterView(this.sessions, (a) => this.resolvedOf(a), this.filter, t) : undefined,
      checklists: this.setup && emptyChecklists(this.setup, t),
    };
    if (this.flow) {
      state.mode = "trace";
      state.trace = traceView(this.flow.trace, this.flow.current, this.flow.history, t);
      return state;
    }
    if (this.historyMode) {
      state.mode = "history";
      state.history = historyView(this.historyMode, (id) => this.annotations.get(id), t);
      return state;
    }
    if (this.overviewMode) {
      state.mode = "overview";
      state.overview = overviewView(this.overviewMode, (id) => {
        const a = this.annotations.get(id);
        return a && itemState(a, this.resolvedOf(a), false);
      }, t);
      return state;
    }
    if (this.quizMode) {
      const a = this.annotations.get(this.quizMode.id);
      if (a) {
        state.mode = "quiz";
        state.quiz = quizView(a, this.quizMode, !!this.resolvedOf(a)?.quizStale, t);
        return state;
      }
    }
    if (this.setup) state.setup = setupView(this.setup, t, {
        test: this.detailTest,
        devPlugin: this.devPlugin(),
        step: this.stepOn,
        quiz: quizEnabled(),
        sharing: this.sharing(),
      });
    const v = this.linesView();
    if (v) {
      state.mode = "lines";
      state.lines = v;
    }
    return state;
  }

  private linesView(): LinesView | undefined {
    const m = this.lines;
    if (!m) return undefined;
    const at = parseCodeId(m.id);
    if (at) {
      const d = m.code;
      const steps = d ? lineSteps(d, d.range.startLine) : [];
      return {
        id: m.id,
        symbol: d?.symbol || at.file,
        summary: d?.summary,
        steps,
        index: Math.min(m.index, Math.max(steps.length - 1, 0)),
        loading: m.loading,
        error: m.error,
        stale: false,
        asking: m.asking,
        askError: m.askError,
      };
    }
    const a = this.annotations.get(m.id);
    if (!a) return undefined;
    const r = this.resolvedOf(a);
    const steps = lineSteps(a, (r?.range ?? a.anchor.range).startLine);
    return {
      id: a.id,
      symbol: a.anchor.symbol || a.anchor.file,
      summary: a.summary,
      steps,
      index: Math.min(m.index, Math.max(steps.length - 1, 0)),
      loading: m.loading,
      error: m.error,
      stale: !!r?.detailStale,
      asking: m.asking,
      askError: m.askError,
    };
  }

  /** File of the code shown in line-by-line mode. */
  private linesFile(): string | undefined {
    const m = this.lines;
    if (!m) return undefined;
    return parseCodeId(m.id)?.file ?? this.annotations.get(m.id)?.anchor.file;
  }

  private updateStatus(): void {
    if (this.flow) {
      const n = traceNumbers(traceMap(this.flow.trace, undefined, new Set())).get(this.flow.current) ?? 0;
      this.status.text = `$(git-merge) ${t("Vergil \u00b7 flow, step {0} of {1}", n, this.flow.trace.steps.length)}`;
      this.status.show();
      return;
    }
    const latest = this.sessions[0];
    if (!latest) {
      this.status.hide();
      return;
    }
    const waiting = this.stepOn ? awaiting(this.sessions).length : 0;
    if (waiting) {
      this.status.text = `$(debug-pause) ${t("Vergil \u00b7 the agent is waiting for you")}`;
      this.status.show();
      return;
    }
    const open = latest.annotations.filter((a) => a.status !== "approved").length;
    this.status.text =
      open === 0
        ? `$(pass) ${t("Vergil \u00b7 all approved")}`
        : open === 1
          ? `$(eye) ${t("Vergil \u00b7 1 change to approve")}`
          : `$(eye) ${t("Vergil \u00b7 {0} changes to approve", open)}`;
    this.status.tooltip = t("Go to the next explanation to read");
    this.status.show();
  }

  // ---- CodeLens ---------------------------------------------------------

  provideCodeLenses(doc: vscode.TextDocument): vscode.CodeLens[] {
    const rel = this.relPath(doc.uri);
    const res = rel ? this.resolved.get(rel) : undefined;
    if (!res) return [];
    const lenses: vscode.CodeLens[] = [];
    for (const r of res.values()) {
      const a = this.annotations.get(r.id);
      if (!a || r.state === "lost") continue;
      const at = new vscode.Range(r.range.startLine - 1, 0, r.range.startLine - 1, 0);
      const title =
        r.state === "changed"
          ? `$(warning) ${t("Vergil: code changed since the explanation")}`
          : a.status === "approved"
            ? `$(pass-filled) ${t("Vergil: approved")}`
            : a.tags?.length
              ? `$(eye) ${t("Vergil: to verify ({0})", a.tags.map((x) => tagLabel(x, t)).join(", "))}`
              : a.why
              ? t("Vergil: explanation ready")
              : t("Vergil: change to review");
      lenses.push(new vscode.CodeLens(at, { title, command: "vergil.toggle", arguments: [a.id] }));
      if (a.kind !== "removed") lenses.push(new vscode.CodeLens(at, { title: t("Line by line"), command: "vergil.lines", arguments: [a.id] }));
      if (a.status !== "approved") lenses.push(new vscode.CodeLens(at, { title: t("Approve"), command: "vergil.approve", arguments: [a.id] }));
    }
    return lenses;
  }

  // ---- sidebar ----------------------------------------------------------

  private async onSidebar(m: WebviewMessage): Promise<void> {
    switch (m.type) {
      case "reveal":
        this.lines = undefined;
        return this.reveal(m.id);
      case "approve":
        return this.setStatus(m.id, "approved");
      case "approveAll":
        return this.approveAll(m.id, m.obvious);
      case "filter":
        this.filter = m.filter;
        if (m.filter === "stale") await this.resolveClosed();
        this.updateViews();
        return;
      case "lines":
        return this.openLines(m.id);
      case "regenerate":
        return this.openLines(m.id, true);
      case "step":
        return this.step(m.index);
      case "ask":
        return this.ask(m.question);
      case "list":
        this.lines = undefined;
        this.quizMode = undefined;
        this.overviewMode = undefined;
        this.historyMode = undefined;
        this.closeFlow();
        this.updateViews();
        return;
      case "openTrace":
        return this.openFlow(m.id);
      case "deleteTrace":
        return this.deleteFlow(m.id);
      case "removeExplanation":
        return this.removeExplanation(m.id);
      case "removeRequest":
        return this.removeRequestExplanations(m.id);
      case "traceStep":
        return this.flowStep(m.id);
      case "traceBack":
        return this.flowBack();
      case "exportTrace":
        return this.exportFlow();
      case "stepMode":
        return this.setStepMode(m.on);
      case "explanations":
        return this.chooseExplanations();
      case "requestChanges":
        return this.requestChanges(m.id);
      case "quiz":
        return this.openQuiz(m.id);
      case "quizAnswer":
        return this.answerQuiz(m.choice);
      case "quizAnother":
        return this.openQuiz(this.quizMode?.id ?? "", true);
      case "exportRequest":
        return this.exportRequest(m.id);
      case "historyItem":
        return this.reveal(m.id);
      case "historyExplain":
        return this.historyMode && this.explainCode(this.historyMode.file, this.historyMode.line);
      case "overview":
        return this.requestOverview(m.id);
      case "overviewItem":
        return this.openOverviewItem(m.index);
      case "overviewRegenerate":
        return this.loadOverview(true);
      case "whysToAgent":
        return this.setWhysToAgent(m.on);
      case "setQuiz":
        await vscode.workspace.getConfiguration("vergil").update("quiz", m.on, vscode.ConfigurationTarget.Global);
        return this.rerender();
      case "sharing":
        return this.setSharing(m.shared);
      case "newTrace":
        return this.newFlow();
      case "importTour":
        return this.importTour();
      case "connect":
        return (await connectAgent(this.root, this.log, m.agent)) ? this.watchConnect() : this.refreshSetup();
      case "allowCodex":
        await allowCodexAnnotate(this.log);
        return this.refreshSetup();
      case "updatePlugin":
        return this.updatePlugin(m.agent);
      case "testDetail":
        return this.testDetail();
      case "openSettings":
        void vscode.commands.executeCommand("workbench.action.openSettings", "vergil");
        return;
      case "openConfig":
        return this.openConfig(m.scope);
    }
  }

  /** Settings changed: the last test result no longer applies. */
  resetDetailTest(): void {
    this.detailTest = undefined;
  }

  async testDetail(): Promise<void> {
    this.detailTest = "running";
    this.updateViews();
    try {
      this.detailTest = await this.backend.testDetail();
    } catch (e) {
      this.detailTest = { ok: false, millis: 0, error: message(e) };
    }
    this.updateViews();
  }

  /** Opens a Vergil configuration file, creating it from a template when missing. */
  private async openConfig(scope: "user" | "project"): Promise<void> {
    const file = scope === "user" ? this.setup?.userFile : this.setup?.projectFile;
    if (!file) return;
    if (!fs.existsSync(file)) {
      fs.mkdirSync(path.dirname(file), { recursive: true });
      fs.writeFileSync(file, JSON.stringify({ language: "", detail: { provider: "claude", model: "haiku" } }, null, 2) + "\n");
    }
    await vscode.window.showTextDocument(vscode.Uri.file(file));
  }

  /** Opens the line-by-line mode, generating the detail first when needed. */
  async openLines(id: string, regenerate = false): Promise<void> {
    const at = parseCodeId(id);
    if (at) return this.explainCode(at.file, at.line, regenerate);
    const a = this.annotations.get(id);
    if (!a) return;
    await this.reveal(id);
    const need = regenerate || !a.lineByLine?.length;
    this.closeFlow();
    this.quizMode = undefined;
    this.overviewMode = undefined;
    this.historyMode = undefined;
    this.lines = { id, index: 0, loading: need };
    this.sidebar.show();
    this.updateViews();
    if (!need) return;
    try {
      const updated = await this.backend.detail(id);
      this.annotations.set(id, updated);
      this.regroup();
      if (this.lines?.id === id) this.lines = { id, index: 0, loading: false };
      const doc = vscode.workspace.textDocuments.find((d) => this.relPath(d.uri) === updated.anchor.file);
      if (doc) await this.resolveDocument(doc);
    } catch (err) {
      this.log.appendLine(`detail ${id}: ${message(err)}`);
      if (this.lines?.id === id) this.lines = { id, index: 0, loading: false, error: message(err) };
    }
    this.updateViews();
  }

  /** Explains the function or type at file:line in the line-by-line mode. */
  async explainCode(file: string, line: number, regenerate = false): Promise<void> {
    const uri = this.absUri(file);
    if (!fs.existsSync(uri.fsPath)) return;
    const doc = await vscode.workspace.openTextDocument(uri);
    const id = codeId(file, line);
    this.closeFlow();
    this.quizMode = undefined;
    this.overviewMode = undefined;
    this.historyMode = undefined;
    this.lines = { id, index: 0, loading: true };
    this.sidebar.show();
    this.updateViews();
    try {
      const d = await this.backend.explainSymbol(file, doc.getText(), line, regenerate);
      if (this.lines?.id === id) this.lines = { id, index: 0, loading: false, code: d };
      const editor = await vscode.window.showTextDocument(doc, { preview: true, preserveFocus: true });
      const r = toVsRange(d.range);
      editor.revealRange(r, vscode.TextEditorRevealType.InCenterIfOutsideViewport);
    } catch (err) {
      this.log.appendLine(`explain ${file}:${line}: ${message(err)}`);
      if (this.lines?.id === id) this.lines = { id, index: 0, loading: false, error: message(err) };
    }
    this.updateViews();
  }

  /** "Explain this function": the declaration under the cursor. */
  async explainAtCursor(): Promise<void> {
    const editor = vscode.window.activeTextEditor;
    const rel = editor && this.relPath(editor.document.uri);
    if (!editor || !rel) {
      void vscode.window.showInformationMessage(t("Vergil: place the cursor inside a function of this project."));
      return;
    }
    await this.explainCode(rel, editor.selection.active.line + 1);
  }

  /** "Why is this here?": every saved explanation about the code at the cursor. */
  async historyAtCursor(): Promise<void> {
    const editor = vscode.window.activeTextEditor;
    const file = editor && this.relPath(editor.document.uri);
    if (!editor || !file) {
      void vscode.window.showInformationMessage(t("Vergil: open a file of this project first."));
      return;
    }
    const line = editor.selection.active.line + 1;
    const mode: NonNullable<typeof this.historyMode> = { file, line, loading: true };
    this.closeFlow();
    this.lines = undefined;
    this.quizMode = undefined;
    this.overviewMode = undefined;
    this.historyMode = mode;
    this.sidebar.show();
    try {
      mode.data = await this.backend.history(file, editor.document.getText(), line);
    } catch (err) {
      this.log.appendLine(`history ${file}:${line}: ${message(err)}`);
      mode.error = message(err);
    }
    mode.loading = false;
    this.updateViews();
  }

  /** Quiz mode: shows the open question of a block, or writes a new one. */
  async openQuiz(id: string, another = false): Promise<void> {
    const a = this.annotations.get(id);
    if (!a || a.kind === "removed") return;
    await this.reveal(id, true);
    this.lines = undefined;
    this.overviewMode = undefined;
    this.historyMode = undefined;
    this.closeFlow();
    const open = another ? undefined : currentQuiz(a.quizzes, !!this.resolvedOf(a)?.quizStale);
    if (open) {
      this.quizMode = { id, index: a.quizzes!.indexOf(open), loading: false };
      this.sidebar.show();
      this.updateViews();
      return;
    }
    this.quizMode = { id, loading: true };
    this.sidebar.show();
    this.updateViews();
    try {
      const updated = await this.backend.quiz(id);
      this.annotations.set(id, updated);
      this.regroup();
      if (this.quizMode?.id === id) this.quizMode = { id, index: (updated.quizzes?.length ?? 1) - 1, loading: false };
    } catch (err) {
      this.log.appendLine(`quiz ${id}: ${message(err)}`);
      if (this.quizMode?.id === id) this.quizMode = { id, loading: false, error: message(err) };
    }
    const doc = vscode.workspace.textDocuments.find((d) => this.relPath(d.uri) === a.anchor.file);
    if (doc) await this.resolveDocument(doc); // quizStale
    this.updateViews();
  }

  private async answerQuiz(choice: number): Promise<void> {
    const m = this.quizMode;
    if (!m || m.index === undefined) return;
    try {
      const updated = await this.backend.answerQuiz(m.id, m.index, choice);
      this.annotations.set(m.id, updated);
      this.regroup();
    } catch (err) {
      m.error = message(err);
    }
    this.updateViews();
  }

  async quiz(arg?: unknown): Promise<void> {
    const id = this.requireId(arg);
    if (id) await this.openQuiz(id);
  }

  /** Asks the detail model about the current step's lines. */
  private async ask(question: string): Promise<void> {
    const m = this.lines;
    const v = this.linesView();
    const file = this.linesFile();
    const st = v?.steps[v.index];
    if (!m || !v || !file || !st) return;
    const doc = vscode.workspace.textDocuments.find((d) => this.relPath(d.uri) === file) ?? (await vscode.workspace.openTextDocument(this.absUri(file)));
    const a = this.annotations.get(m.id);
    const block = m.code?.range ?? (a ? (this.resolvedOf(a)?.range ?? a.anchor.range) : undefined);
    if (!block) return;
    m.asking = true;
    m.askError = undefined;
    this.updateViews();
    try {
      const qa = await this.backend.ask({
        id: a?.id, file, text: doc.getText(), block, step: { startLine: st.range[0], endLine: st.range[1] },
        symbol: v.symbol, question,
      });
      if (a) a.qa = [...(a.qa ?? []), qa];
      else if (m.code) m.code.qa = [...(m.code.qa ?? []), qa];
    } catch (err) {
      m.askError = message(err);
    }
    m.asking = false;
    this.updateViews();
  }

  private step(index: number): void {
    const v = this.linesView();
    if (!this.lines || !v || v.steps.length === 0) return;
    this.lines.index = Math.max(0, Math.min(index, v.steps.length - 1));
    this.updateViews();
  }

  // ---- guided flows -------------------------------------------------------

  async openFlow(id: string): Promise<void> {
    try {
      const trace = await this.backend.trace(id);
      this.lines = undefined;
      this.quizMode = undefined;
      this.overviewMode = undefined;
      this.historyMode = undefined;
      this.flow = { trace, current: trace.entry, history: [trace.entry] };
      this.sidebar.show();
      await this.showFlowStep();
    } catch (e) {
      void vscode.window.showErrorMessage(t("Vergil: could not open the flow ({0})", message(e)));
    }
  }

  async flowStep(stepId: string): Promise<void> {
    if (!this.flow || !this.flow.trace.steps.some((s) => s.id === stepId)) return;
    if (this.flow.current !== stepId) this.flow.history.push(stepId);
    this.flow.current = stepId;
    await this.showFlowStep();
  }

  async flowBack(): Promise<void> {
    if (!this.flow || this.flow.history.length < 2) return;
    this.flow.history.pop();
    this.flow.current = this.flow.history[this.flow.history.length - 1]!;
    await this.showFlowStep();
  }

  private closeFlow(): void {
    this.flow = undefined;
    this.flowThread?.dispose();
    this.flowThread = undefined;
    for (const e of vscode.window.visibleTextEditors) e.setDecorations(this.badgeDeco, []);
  }

  /** Opens the current step's file, highlights the step and shows its card. */
  private async showFlowStep(): Promise<void> {
    const f = this.flow;
    const st = f?.trace.steps.find((s) => s.id === f.current);
    if (!f || !st) return;
    this.flowThread?.dispose();
    this.flowThread = undefined;
    const uri = this.absUri(st.anchor.file);
    if (fs.existsSync(uri.fsPath)) {
      const doc = await vscode.workspace.openTextDocument(uri);
      const editor = await vscode.window.showTextDocument(doc, { preview: true, preserveFocus: true });
      const range = toVsRange(st.range);
      editor.revealRange(range, vscode.TextEditorRevealType.InCenterIfOutsideViewport);
      const body = new vscode.MarkdownString(traceCardMarkdown(f.trace, st.id, t), true);
      body.isTrusted = { enabledCommands: ENABLED_COMMANDS };
      body.supportHtml = true;
      const thread = this.flowComments.createCommentThread(uri, range, [
        { body, mode: vscode.CommentMode.Preview, author: { name: f.trace.title, iconPath: vscode.Uri.joinPath(this.extensionUri, "media", "vergil.svg") } },
      ]);
      thread.canReply = false;
      thread.label = t("Vergil flow");
      thread.collapsibleState = vscode.CommentThreadCollapsibleState.Expanded;
      this.flowThread = thread;
    } else {
      void vscode.window.showWarningMessage(t("Vergil: {0} no longer exists.", st.anchor.file));
    }
    this.updateViews();
  }

  private async deleteFlow(id: string): Promise<void> {
    const title = this.traces.find((x) => x.id === id)?.title ?? id;
    const del = t("Delete");
    if ((await vscode.window.showWarningMessage(t("Delete the flow \"{0}\"?", title), { modal: true }, del)) !== del) return;
    try {
      await this.backend.deleteTrace(id);
    } catch (e) {
      void vscode.window.showErrorMessage(message(e));
    }
    await this.refreshTraces();
  }

  /** Removes one explanation: the one given, else the one at the cursor, else the current one. */
  async removeExplanation(arg?: unknown): Promise<void> {
    const id = this.requireId(arg);
    const a = id ? this.annotations.get(id) : undefined;
    if (a) await this.removeExplanations([a.id], t("Remove the explanation of {0}?", a.anchor.symbol || a.anchor.file));
  }

  /** Removes every explanation of a request. */
  async removeRequestExplanations(sessionId: string): Promise<void> {
    const s = this.sessions.find((x) => x.id === sessionId);
    if (!s) return;
    const title = s.title || t("Changes of {0}", s.startedAt ? new Date(s.startedAt).toLocaleString() : "");
    const ids = s.annotations.map((a) => a.id);
    await this.removeExplanations(ids, ids.length === 1 ? t("Remove the explanation of \"{0}\"?", title) : t("Remove the {0} explanations of \"{1}\"?", ids.length, title));
  }

  /** Removes every explanation in a file: the one given, else the open one. */
  async removeFileExplanations(uri?: vscode.Uri): Promise<void> {
    const target = uri ?? vscode.window.activeTextEditor?.document.uri;
    const file = target && this.relPath(target);
    if (!file) {
      void vscode.window.showInformationMessage(t("Vergil: open a file of this project first."));
      return;
    }
    const ids = [...this.annotations.values()].filter((a) => a.anchor.file === file).map((a) => a.id);
    if (ids.length === 0) {
      void vscode.window.showInformationMessage(t("Vergil: {0} has no explanations.", file));
      return;
    }
    await this.removeExplanations(ids, ids.length === 1 ? t("Remove the explanation in {0}?", file) : t("Remove the {0} explanations in {1}?", ids.length, file));
  }

  private async removeExplanations(ids: string[], question: string): Promise<void> {
    const remove = t("Remove");
    const detail = t("The code stays as it is: only the explanations go.");
    if ((await vscode.window.showWarningMessage(question, { modal: true, detail }, remove)) !== remove) return;
    try {
      await this.backend.deleteAnnotations(ids);
    } catch (e) {
      void vscode.window.showErrorMessage(message(e));
    }
    if (this.currentId && ids.includes(this.currentId)) this.currentId = undefined;
    await this.refreshAll();
  }

  async exportFlow(): Promise<void> {
    const f = this.flow;
    if (!f) return;
    try {
      const { path: rel } = await this.backend.exportTrace(f.trace.id, f.history.length > 1 ? f.history : []);
      const open = t("Open");
      const choice = await vscode.window.showInformationMessage(t("Vergil: flow exported to {0}.", rel), open);
      if (choice === open) await vscode.window.showTextDocument(this.absUri(rel));
    } catch (e) {
      void vscode.window.showErrorMessage(t("Vergil: could not export the flow ({0})", message(e)));
    }
  }

  /**
   * Asks what to follow, then has Claude Code explore the code and write the
   * flow in the background. Without a connected Claude Code, it copies the
   * command to give to the agent instead.
   */
  async newFlow(): Promise<void> {
    if (this.writingFlow) {
      void vscode.window.showInformationMessage(t("Vergil: a flow is already being written."));
      return;
    }
    const query = (await vscode.window.showInputBox({
      title: t("New flow"),
      prompt: t("What do you want to follow through the code? Your agent explores it and writes the flow."),
      placeHolder: t("e.g. checkout of an order"),
    }))?.trim();
    if (!query || this.writingFlow) return;
    this.writingFlow = true;
    try {
      const setup = await this.backend.setupStatus().catch(() => undefined);
      const pluginDir = this.devPluginDir();
      if (!setup?.agents.some((a) => a.id === "claude" && a.cli && (a.connected || pluginDir))) return await this.copyTraceCommand(query);
      await this.writeFlow(query, pluginDir);
    } finally {
      this.writingFlow = false;
    }
  }

  private async writeFlow(query: string, pluginDir: string | undefined): Promise<void> {
    const abort = new AbortController();
    const before = new Map((await this.backend.traces().catch(() => this.traces)).map((x) => [x.id, x.createdAt]));
    try {
      const reply = await vscode.window.withProgress(
        { location: vscode.ProgressLocation.Notification, title: t("Vergil: Claude is exploring the code for \"{0}\"...", query), cancellable: true },
        (_, token) => {
          token.onCancellationRequested(() => abort.abort());
          return runTrace(query, { root: this.root, pluginDir, signal: abort.signal });
        },
      );
      this.log.appendLine(`new flow: ${reply}`);
      await this.refreshTraces();
      // The same title replaces a flow: same id, new date. Newest first.
      const made = this.traces.find((x) => before.get(x.id) !== x.createdAt);
      if (!made) throw new Error(reply);
      const open = t("Open");
      void vscode.window.showInformationMessage(t("Vergil: the flow \"{0}\" is ready.", made.title), open).then((c) => (c === open ? this.openFlow(made.id) : undefined));
    } catch (e) {
      if (abort.signal.aborted) return;
      this.log.appendLine(`new flow failed: ${message(e)}`);
      const copy = t("Copy the command");
      void vscode.window
        .showErrorMessage(t("Vergil: could not write the flow ({0})", message(e)), copy)
        .then((c) => (c === copy ? this.copyTraceCommand(query) : undefined));
    }
  }

  private async copyTraceCommand(query: string): Promise<void> {
    await vscode.env.clipboard.writeText(traceCommand(query));
    void vscode.window.showInformationMessage(
      t("Vergil: command copied. Paste it into Claude Code in this folder; the flow appears in the sidebar when it is ready."),
    );
  }

  async importTour(): Promise<void> {
    const found = await vscode.workspace.findFiles(".tours/**/*.tour", "**/node_modules/**", 200);
    let file: string | undefined;
    if (found.length) {
      const pick = await vscode.window.showQuickPick(
        found.map((u) => ({ label: path.basename(u.fsPath), description: this.relPath(u), uri: u })),
        { title: t("Import from CodeTour") },
      );
      file = pick && this.relPath(pick.uri);
    } else {
      const picked = await vscode.window.showOpenDialog({ canSelectMany: false, filters: { CodeTour: ["tour"] }, defaultUri: vscode.Uri.file(this.root) });
      file = picked?.[0] && this.relPath(picked[0]);
    }
    if (!file) return;
    try {
      const summary = await this.backend.importTour(file);
      await this.refreshTraces();
      await this.openFlow(summary.id);
      if (summary.existing) void vscode.window.showInformationMessage(t("Vergil: \"{0}\" is already among your flows.", summary.title));
    } catch (e) {
      void vscode.window.showErrorMessage(t("Vergil: could not import {0} ({1})", file, message(e)));
    }
  }

  /** Highlights the lines of the current step in the editor and scrolls to them. */
  private highlightStep(): void {
    if (this.flow) return this.highlightFlowStep();
    if (this.quizMode) return this.highlightQuizLines();
    const v = this.linesView();
    const file = this.linesFile();
    const st = v?.steps[v.index];
    for (const editor of vscode.window.visibleTextEditors) {
      if (!file || !v || v.loading || !st || this.relPath(editor.document.uri) !== file) {
        editor.setDecorations(this.stepDeco, []);
        continue;
      }
      const range = toVsRange({ startLine: st.range[0], endLine: st.range[1] });
      editor.setDecorations(this.stepDeco, [range]);
      editor.revealRange(range, vscode.TextEditorRevealType.InCenterIfOutsideViewport);
    }
  }

  /** Once a question is answered, the lines that hold its answer. */
  private highlightQuizLines(): void {
    const m = this.quizMode!;
    const a = this.annotations.get(m.id);
    const q = m.index !== undefined ? a?.quizzes?.[m.index] : undefined;
    const r = a && this.resolvedOf(a);
    const show = a && q?.lines && q.chosen !== undefined && r && r.state !== "lost";
    for (const editor of vscode.window.visibleTextEditors) {
      if (!show || this.relPath(editor.document.uri) !== a.anchor.file) {
        editor.setDecorations(this.stepDeco, []);
        continue;
      }
      const start = r.range.startLine;
      const range = toVsRange({ startLine: start + q.lines![0] - 1, endLine: start + q.lines![1] - 1 });
      editor.setDecorations(this.stepDeco, [range]);
      editor.revealRange(range, vscode.TextEditorRevealType.InCenterIfOutsideViewport);
    }
  }

  /** The current flow step and its branch badges ("branch: expired"). */
  private highlightFlowStep(): void {
    const f = this.flow!;
    const st = f.trace.steps.find((s) => s.id === f.current);
    for (const editor of vscode.window.visibleTextEditors) {
      const mine = st && this.relPath(editor.document.uri) === st.anchor.file && st.state !== "lost";
      editor.setDecorations(this.stepDeco, mine ? [toVsRange(st.range)] : []);
      editor.setDecorations(
        this.badgeDeco,
        mine
          ? (st.markLines ?? []).map((m) => ({
              range: new vscode.Range(m.line - 1, Number.MAX_SAFE_INTEGER, m.line - 1, Number.MAX_SAFE_INTEGER),
              renderOptions: { after: { contentText: t("branch: {0}", m.label) } },
            }))
          : [],
      );
    }
  }

  // ---- commands ---------------------------------------------------------

  private setCurrent(id: string | undefined): void {
    this.currentId = id;
    for (const [tid, thread] of this.threads) {
      thread.collapsibleState =
        tid === id ? vscode.CommentThreadCollapsibleState.Expanded : vscode.CommentThreadCollapsibleState.Collapsed;
    }
  }

  private async setStatus(id: string, status: Status, feedback?: string): Promise<void> {
    try {
      const updated = await this.backend.setStatus(id, status, feedback);
      this.annotations.set(id, updated);
      this.regroup();
    } catch (e) {
      void vscode.window.showErrorMessage(t("Vergil: could not update the explanation ({0})", message(e)));
      return;
    }
    const a = this.annotations.get(id);
    const doc = a && vscode.workspace.textDocuments.find((d) => this.relPath(d.uri) === a.anchor.file);
    if (a && doc) this.render(a.anchor.file, doc);
    this.updateViews();
  }

  /** Approves what is left of a request, or only its obvious changes. */
  private async approveAll(sessionId: string, obvious: boolean): Promise<void> {
    const s = this.sessions.find((x) => x.id === sessionId);
    if (!s) return;
    const { ids, unopened } = bulkApproval(s, obvious);
    if (ids.length === 0) return;
    if (unopened.length) {
      const read = t("Read them first");
      const all = t("Approve all");
      const choice = await vscode.window.showWarningMessage(
        unopened.length === 1 ? t("1 change to verify was never opened. Approve everything anyway?") : t("{0} changes to verify were never opened. Approve everything anyway?", unopened.length),
        { modal: true, detail: unopened.map((a) => `${a.anchor.symbol || a.anchor.file}: ${a.check ?? ""}`).join("\n") },
        read,
        all,
      );
      if (choice === read) return this.reveal(unopened[0]!.id);
      if (choice !== all) return;
    }
    try {
      for (const a of await this.backend.setStatuses(ids, "approved")) this.annotations.set(a.id, a);
      this.regroup();
    } catch (e) {
      void vscode.window.showErrorMessage(t("Vergil: could not update the explanation ({0})", message(e)));
    }
    await this.rerender();
  }

  /** Locates the explanations of files that are not open, for the "not aligned" filter. */
  private async resolveClosed(): Promise<void> {
    const open = new Set(vscode.workspace.textDocuments.map((d) => this.relPath(d.uri)));
    const files = new Set([...this.annotations.values()].map((a) => a.anchor.file).filter((f) => !open.has(f)));
    for (const file of files) {
      try {
        const text = await fs.promises.readFile(this.absUri(file).fsPath, "utf8").catch(() => ""); // deleted: nothing is found
        this.resolved.set(file, new Map((await this.backend.resolve(file, text)).map((r) => [r.id, r])));
      } catch (e) {
        this.log.appendLine(`resolve ${file} failed: ${message(e)}`);
      }
    }
  }

  async reveal(id: string, preserveFocus = false): Promise<void> {
    const a = this.annotations.get(id);
    if (!a) return;
    const file = this.absUri(a.anchor.file);
    if (!fs.existsSync(file.fsPath)) {
      void vscode.window.showWarningMessage(t("Vergil: {0} no longer exists.", a.anchor.file));
      return;
    }
    const doc = await vscode.workspace.openTextDocument(file);
    const editor = await vscode.window.showTextDocument(doc, { preview: false, preserveFocus });
    await this.resolveDocument(doc);
    const r = this.resolved.get(a.anchor.file)?.get(id);
    const range = toVsRange(r?.range ?? a.anchor.range);
    editor.selection = new vscode.Selection(range.start, range.start);
    editor.revealRange(range, vscode.TextEditorRevealType.InCenterIfOutsideViewport);
    this.setCurrent(id);
    if (r?.state === "lost") void vscode.window.showWarningMessage(t("Vergil: the explained code can no longer be found."));
    if (a.status === "pending") await this.setStatus(id, "read");
    else this.updateViews();
  }

  async toggle(id: string): Promise<void> {
    const thread = this.threads.get(id);
    if (thread?.collapsibleState === vscode.CommentThreadCollapsibleState.Expanded) {
      this.setCurrent(undefined);
      this.updateViews();
      return;
    }
    await this.reveal(id);
  }

  /** The annotation under the cursor, if any, else the current one. */
  private contextId(): string | undefined {
    const editor = vscode.window.activeTextEditor;
    const rel = editor && this.relPath(editor.document.uri);
    const res = rel ? this.resolved.get(rel) : undefined;
    if (editor && res) {
      const line = editor.selection.active.line + 1;
      for (const r of res.values()) if (r.range.startLine <= line && line <= r.range.endLine) return r.id;
    }
    return this.currentId;
  }

  private requireId(arg: unknown): string | undefined {
    const id = idFrom(arg) ?? this.contextId();
    if (!id) void vscode.window.showInformationMessage(t("Vergil: place the cursor in an explained block, or pick one in the Vergil view."));
    return id;
  }

  async approve(arg?: unknown): Promise<void> {
    const id = this.requireId(arg);
    if (id) await this.setStatus(id, "approved");
  }

  async lineByLine(arg?: unknown): Promise<void> {
    const id = this.requireId(arg);
    if (id) await this.openLines(id);
  }

  /** Regenerates the summary and line-by-line notes. */
  async detail(arg?: unknown): Promise<void> {
    const id = this.requireId(arg);
    if (!id) return;
    if (this.lines?.id === id) return this.openLines(id, true);
    const a = this.annotations.get(id);
    const name = a?.anchor.symbol || a?.anchor.file || "";
    try {
      await vscode.window.withProgress(
        { location: vscode.ProgressLocation.Notification, title: t("Vergil: explaining {0} in detail...", name) },
        () => this.backend.detail(id),
      );
      await this.refreshAll();
    } catch (err) {
      this.log.appendLine(`detail ${id}: ${message(err)}`);
      const settings = t("Open Settings");
      const showLog = t("Show Log");
      const choice = await vscode.window.showErrorMessage(t("Vergil: could not explain {0}: {1}", name, message(err)), settings, showLog);
      if (choice === settings) void vscode.commands.executeCommand("workbench.action.openSettings", "vergil.detail");
      if (choice === showLog) this.log.show();
    }
  }

  async unapprove(arg?: unknown): Promise<void> {
    const id = idFrom(arg) ?? this.contextId();
    if (id) await this.setStatus(id, "read");
  }

  async next(arg?: unknown): Promise<void> {
    const a = nextAnnotation(this.sessions, idFrom(arg) ?? this.currentId);
    if (!a) {
      void vscode.window.showInformationMessage(t("Vergil: every explanation of this request is approved."));
      return;
    }
    this.lines = undefined;
    await this.reveal(a.id);
  }

  async previous(): Promise<void> {
    const a = previousAnnotation(this.sessions, this.currentId);
    if (!a) return;
    this.lines = undefined;
    await this.reveal(a.id);
  }

  /** Next or previous step of the line-by-line mode. */
  moveStep(delta: number): void {
    const v = this.linesView();
    if (v) this.step(v.index + delta);
  }

  async goToSymbol(symbol: string, file: string, line: number): Promise<void> {
    const name = symbol.split(/[.:#]/).pop()?.replace(/\(\)$/, "") ?? symbol;
    if (file) {
      const uri = this.absUri(file);
      if (fs.existsSync(uri.fsPath)) {
        const doc = await vscode.workspace.openTextDocument(uri);
        let target = line > 0 ? line - 1 : -1;
        if (target < 0) {
          const re = new RegExp(`\\b${name.replace(/[^\w]/g, "")}\\b`);
          for (let i = 0; i < doc.lineCount && target < 0; i++) if (re.test(doc.lineAt(i).text)) target = i;
        }
        const pos = new vscode.Position(Math.max(0, Math.min(target, doc.lineCount - 1)), 0);
        await vscode.window.showTextDocument(doc, { selection: new vscode.Range(pos, pos), preview: true });
        return;
      }
    }
    const found = await vscode.commands.executeCommand<vscode.SymbolInformation[]>("vscode.executeWorkspaceSymbolProvider", name);
    const best = found?.find((s) => s.name === name) ?? found?.[0];
    if (!best) {
      void vscode.window.showWarningMessage(t("Vergil: symbol {0} not found.", symbol));
      return;
    }
    await vscode.window.showTextDocument(best.location.uri, { selection: best.location.range, preview: true });
  }

  dispose(): void {
    if (this.connectPoll) clearInterval(this.connectPoll);
    for (const th of this.threads.values()) th.dispose();
    this.comments.dispose();
    this.status.dispose();
    this.openDeco.dispose();
    this.staleDeco.dispose();
    this.stepDeco.dispose();
    this.badgeDeco.dispose();
    this.flowThread?.dispose();
    this.flowComments.dispose();
  }
}

/** Runs `<cli> --version`; undefined when the command is not installed. */
function cliVersion(cli: string): Promise<string | undefined> {
  return new Promise((resolve) => {
    execFile(cli, ["--version"], { timeout: 15000, shell: process.platform === "win32" }, (err, stdout) =>
      resolve(err ? undefined : stdout.trim()),
    );
  });
}

/** Adds .vergil/ to the project's .gitignore; returns a sentence for the user, or "". */
function ignoreVergil(root: string): string {
  const gitignore = path.join(root, ".gitignore");
  const current = fs.existsSync(gitignore) ? fs.readFileSync(gitignore, "utf8") : undefined;
  if (current === undefined && !fs.existsSync(path.join(root, ".git"))) return "";
  const next = withVergilIgnored(current);
  if (next === undefined) return "";
  fs.writeFileSync(gitignore, next);
  return " " + t("Added .vergil/ to .gitignore: explanations stay local unless you remove that line.");
}

/**
 * Connects an agent to this project: installs the Vergil plugin from the
 * marketplace in a visible terminal and keeps .vergil/ out of git.
 */
async function connectAgent(root: string, log: vscode.OutputChannel, preset?: "claude" | "codex"): Promise<boolean> {
  const choices = [
    { label: "Claude Code", description: t("installs the Vergil plugin"), id: "claude" as const },
    { label: "Codex CLI", description: t("installs the Vergil plugin"), id: "codex" as const },
  ];
  const pick =
    choices.find((c) => c.id === preset) ??
    (await vscode.window.showQuickPick(choices, { title: t("Vergil: Connect an agent"), placeHolder: t("Which agent writes the code in this project?") }));
  if (!pick) return false;
  const cli = pick.id;
  const version = await cliVersion(cli);
  if (!version) {
    const docs = t("Install {0}", pick.label);
    const url = cli === "claude" ? "https://code.claude.com/docs" : "https://developers.openai.com/codex/cli";
    const choice = await vscode.window.showErrorMessage(t("Vergil: the {0} command was not found. Install {1}, then connect again.", cli, pick.label), docs);
    if (choice === docs) void vscode.env.openExternal(vscode.Uri.parse(url));
    return false;
  }
  log.appendLine(`connect: ${pick.label} ${version}`);
  const terminal = vscode.window.createTerminal({ name: t("Vergil: connect {0}", pick.label), cwd: root });
  terminal.show();
  terminal.sendText(cli === "claude" ? claudeInstallCommand(parseVersion(version)) : codexInstallCommand());
  const ignored = ignoreVergil(root);

  if (cli === "claude") {
    void vscode.window.showInformationMessage(
      t("Vergil: when the install finishes in the terminal, start (or restart) Claude Code in this folder.") + ignored,
    );
    return true;
  }
  await allowCodexAnnotate(log);
  void vscode.window.showInformationMessage(
    t("Vergil: when the install finishes, start Codex in this folder and trust the Vergil hooks when Codex asks: without them changes are not recorded.") + ignored,
  );
  return true;
}

/**
 * Codex asks before every MCP tool call unless the tool is allowed in its
 * config: offers to allow annotate in ~/.codex/config.toml.
 */
async function allowCodexAnnotate(log: vscode.OutputChannel): Promise<void> {
  const config = path.join(process.env.CODEX_HOME || path.join(os.homedir(), ".codex"), "config.toml");
  const read = () => (fs.existsSync(config) ? fs.readFileSync(config, "utf8") : undefined);
  if (withCodexApproval(read()) === undefined) return;
  const allow = t("Allow");
  const choice = await vscode.window.showInformationMessage(
    t("Let Codex record explanations without asking each time? Vergil will add a setting for its annotate tool to {0}.", config),
    { modal: true, detail: t("annotate only writes explanations under .vergil/ in your project.") },
    allow,
  );
  if (choice !== allow) return;
  // The install runs in the terminal meanwhile and writes this file too: read
  // it again now and only append, so its plugin and marketplace tables stay.
  const current = read();
  const next = withCodexApproval(current);
  if (next === undefined) return;
  fs.mkdirSync(path.dirname(config), { recursive: true });
  fs.appendFileSync(config, next.slice((current ?? "").length));
  log.appendLine(`connect: allowed annotate in ${config}`);
}

/** Commands get an annotation id from links, lenses and the sidebar. */
function idFrom(arg: unknown): string | undefined {
  if (typeof arg === "string") return arg;
  const id = (arg as { vergilId?: unknown } | undefined)?.vergilId;
  return typeof id === "string" ? id : undefined;
}

function pickRoot(): string | undefined {
  const folders = vscode.workspace.workspaceFolders ?? [];
  const withData = folders.find((f) => fs.existsSync(path.join(f.uri.fsPath, ".vergil")));
  return (withData ?? folders[0])?.uri.fsPath;
}

export function activate(context: vscode.ExtensionContext): void {
  // Share the bundled binary with the agent plugins, so they need no download.
  seedSharedBinary(context.extensionPath, String(context.extension.packageJSON.version ?? "")).catch(() => undefined);
  const root = pickRoot();
  if (!root) return;
  const log = vscode.window.createOutputChannel("Vergil");
  const binary = findBackend(vscode.workspace.getConfiguration("vergil").get<string>("backendPath", ""), root, context.extensionPath);
  const backend = new Backend(
    binary,
    root,
    (l) => log.appendLine(l),
    (msg) => {
      const settings = t("Open Settings");
      const showLog = t("Show Log");
      void vscode.window
        .showErrorMessage(t('Vergil: {0}. Build it with "make backend" or set vergil.backendPath.', msg), settings, showLog)
        .then((choice) => {
          if (choice === settings) void vscode.commands.executeCommand("workbench.action.openSettings", "vergil.backendPath");
          if (choice === showLog) log.show();
        });
    },
    () => settingsEnv((key) => vscode.workspace.getConfiguration("vergil").get<string>(key)),
  );
  const vergil = new Vergil(root, backend, context.extensionUri, log, binary);

  const refresh = debounce(() => void vergil.refreshAll(), 150);
  const pendingDocs = new Map<string, NodeJS.Timeout>();
  const resolveSoon = (doc: vscode.TextDocument) => {
    const key = doc.uri.toString();
    clearTimeout(pendingDocs.get(key));
    pendingDocs.set(key, setTimeout(() => void vergil.resolveDocument(doc), 300));
  };

  const watcher = vscode.workspace.createFileSystemWatcher(new vscode.RelativePattern(root, ".vergil/{annotations,prompts,traces}/*.json"));
  // Written by the hooks and the MCP server: the agents' signs of life.
  const signals = vscode.workspace.createFileSystemWatcher(new vscode.RelativePattern(root, ".vergil/state/agents.json"));
  const refreshSetup = debounce(() => void vergil.refreshSetup(), 150);
  context.subscriptions.push(
    log,
    backend,
    vergil,
    watcher,
    signals,
    signals.onDidCreate(refreshSetup),
    signals.onDidChange(refreshSetup),
    watcher.onDidCreate(refresh),
    watcher.onDidChange(refresh),
    watcher.onDidDelete(refresh),
    vscode.window.registerWebviewViewProvider(Sidebar.viewId, vergil.sidebar, { webviewOptions: { retainContextWhenHidden: true } }),
    vscode.languages.registerCodeLensProvider({ scheme: "file" }, vergil),
    vscode.workspace.onDidOpenTextDocument((d) => void vergil.resolveDocument(d)),
    vscode.workspace.onDidChangeTextDocument((e) => resolveSoon(e.document)),
    vscode.window.onDidChangeVisibleTextEditors((eds) => eds.forEach((e) => void vergil.resolveDocument(e.document))),
    vscode.commands.registerCommand("vergil.reveal", (id: string) => vergil.reveal(id)),
    vscode.commands.registerCommand("vergil.toggle", (id: string) => vergil.toggle(id)),
    vscode.commands.registerCommand("vergil.approve", (arg?: unknown) => vergil.approve(arg)),
    vscode.commands.registerCommand("vergil.unapprove", (arg?: unknown) => vergil.unapprove(arg)),
    vscode.commands.registerCommand("vergil.next", (arg?: unknown) => vergil.next(arg)),
    vscode.commands.registerCommand("vergil.previous", () => vergil.previous()),
    vscode.commands.registerCommand("vergil.stepNext", () => vergil.moveStep(1)),
    vscode.commands.registerCommand("vergil.stepPrevious", () => vergil.moveStep(-1)),
    vscode.commands.registerCommand("vergil.lines", (arg?: unknown) => vergil.lineByLine(arg)),
    vscode.commands.registerCommand("vergil.detail", (arg?: unknown) => vergil.detail(arg)),
    vscode.commands.registerCommand("vergil.traceStep", (stepId: string) => vergil.flowStep(stepId)),
    vscode.commands.registerCommand("vergil.openTrace", (id: string) => vergil.openFlow(id)),
    vscode.commands.registerCommand("vergil.exportTrace", () => vergil.exportFlow()),
    vscode.commands.registerCommand("vergil.exportRequest", () => vergil.exportRequest()),
    vscode.commands.registerCommand("vergil.quiz", (arg?: unknown) => vergil.quiz(arg)),
    vscode.commands.registerCommand("vergil.removeExplanation", (arg?: unknown) => vergil.removeExplanation(arg)),
    vscode.commands.registerCommand("vergil.removeFileExplanations", (uri?: vscode.Uri) => vergil.removeFileExplanations(uri instanceof vscode.Uri ? uri : undefined)),
    vscode.commands.registerCommand("vergil.explanations", () => vergil.chooseExplanations()),
    vscode.commands.registerCommand("vergil.history", () => vergil.historyAtCursor()),
    vscode.commands.registerCommand("vergil.overview", () => vergil.fileOverview(undefined, true)),
    vscode.commands.registerCommand("vergil.overviewFile", (uri?: vscode.Uri) => vergil.fileOverview(uri instanceof vscode.Uri ? uri : undefined, false)),
    vscode.commands.registerCommand("vergil.overviewRequest", () => vergil.requestOverview()),
    vscode.commands.registerCommand("vergil.requestChanges", (arg?: unknown) => vergil.requestChanges(arg)),
    vscode.commands.registerCommand("vergil.toggleStepMode", () => vergil.toggleStepMode()),
    vscode.commands.registerCommand("vergil.newTrace", () => vergil.newFlow()),
    vscode.commands.registerCommand("vergil.importTour", () => vergil.importTour()),
    vscode.commands.registerCommand("vergil.explainSymbol", () => vergil.explainAtCursor()),
    vscode.commands.registerCommand("vergil.explainAt", (file: string, line: number) => vergil.explainCode(file, line)),
    vscode.commands.registerCommand("vergil.goToSymbol", (s: string, f: string, l: number) => vergil.goToSymbol(s, f, l)),
    vscode.commands.registerCommand("vergil.connect", async () => {
      await ((await connectAgent(root, log)) ? vergil.watchConnect() : vergil.refreshSetup());
    }),
    vscode.commands.registerCommand("vergil.testDetail", () => vergil.testDetail()),
    vscode.window.onDidChangeWindowState((w) => w.focused && void vergil.refreshSetup()),
    vscode.commands.registerCommand("vergil.refresh", () => vergil.refreshAll()),
    vscode.commands.registerCommand("vergil.restartBackend", () => {
      backend.restart();
      return vergil.refreshAll();
    }),
    vscode.workspace.onDidChangeConfiguration((e) => {
      if (e.affectsConfiguration("vergil.quiz")) void vergil.rerender();
      if (e.affectsConfiguration("vergil.language") || e.affectsConfiguration("vergil.detail")) {
        backend.restart();
        vergil.resetDetailTest();
        void vergil.refreshSetup();
      }
    }),
    { dispose: () => pendingDocs.forEach((timer) => clearTimeout(timer)) },
  );
  void vergil.refreshAll();
}

export function deactivate(): void {}
