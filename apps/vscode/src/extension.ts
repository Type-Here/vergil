// Vergil for VS Code: a thin frontend over the `vergil serve` backend.
import { execFile } from "node:child_process";
import * as fs from "node:fs";
import * as os from "node:os";
import * as path from "node:path";
import * as vscode from "vscode";
import { Backend, findBackend } from "./backend";
import {
  claudeInstallCommand,
  codexInstallCommand,
  explanationMarkdown,
  groupSessions,
  lineSteps,
  nextAnnotation,
  parseVersion,
  positionInSession,
  settingsEnv,
  sidebarGroups,
  sidebarStrings,
  type LinesView,
  type Session,
  type SidebarState,
  type WebviewMessage,
  withCodexApproval,
  withVergilIgnored,
} from "./logic";
import { Sidebar } from "./sidebar";
import type { Annotation, Prompt, Resolved, Status } from "./types";

const t = vscode.l10n.t;
const ENABLED_COMMANDS = ["vergil.approve", "vergil.unapprove", "vergil.next", "vergil.goToSymbol", "vergil.detail", "vergil.lines"];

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
  id: string;
  index: number;
  loading: boolean;
  error?: string;
}

class Vergil implements vscode.CodeLensProvider {
  private annotations = new Map<string, Annotation>();
  private prompts: Prompt[] = [];
  private sessions: Session[] = [];
  /** Resolved positions per project-relative file. */
  private resolved = new Map<string, Map<string, Resolved>>();
  private threads = new Map<string, vscode.CommentThread>();
  private currentId: string | undefined;
  private lines: LinesMode | undefined;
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
    const docs = new Set(vscode.window.visibleTextEditors.map((e) => e.document));
    for (const doc of vscode.workspace.textDocuments) docs.add(doc);
    await Promise.all([...docs].map((d) => this.resolveDocument(d)));
    this.updateViews();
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
        t,
      }),
      true,
    );
    body.isTrusted = { enabledCommands: ENABLED_COMMANDS };
    body.supportHtml = true;
    const comment: vscode.Comment = {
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
    this.updateStatus();
    this.sidebar.update(this.sidebarState());
    this.highlightStep();
  }

  private sidebarState(): SidebarState {
    const groups = sidebarGroups(this.sessions, (a) => this.resolvedOf(a), this.currentId, t);
    const state: SidebarState = { mode: "list", current: groups[0], earlier: groups.slice(1), strings: sidebarStrings(t) };
    const v = this.linesView();
    if (v) {
      state.mode = "lines";
      state.lines = v;
    }
    return state;
  }

  private linesView(): LinesView | undefined {
    const m = this.lines;
    const a = m && this.annotations.get(m.id);
    if (!m || !a) return undefined;
    const r = this.resolvedOf(a);
    const steps = lineSteps(a, (r?.range ?? a.anchor.range).startLine);
    return {
      id: a.id,
      symbol: a.anchor.symbol || a.anchor.file,
      steps,
      index: Math.min(m.index, Math.max(steps.length - 1, 0)),
      loading: m.loading,
      error: m.error,
      stale: !!r?.detailStale,
    };
  }

  private updateStatus(): void {
    const latest = this.sessions[0];
    if (!latest) {
      this.status.hide();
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
            : t("Vergil: explanation ready");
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
      case "lines":
        return this.openLines(m.id);
      case "regenerate":
        return this.openLines(m.id, true);
      case "step":
        return this.step(m.index);
      case "list":
        this.lines = undefined;
        this.updateViews();
        return;
      case "connect":
        return connectAgent(this.root, this.log);
    }
  }

  /** Opens the line-by-line mode, generating the detail first when needed. */
  async openLines(id: string, regenerate = false): Promise<void> {
    const a = this.annotations.get(id);
    if (!a) return;
    await this.reveal(id);
    const need = regenerate || !a.lineByLine?.length;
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

  private step(index: number): void {
    const v = this.linesView();
    if (!this.lines || !v || v.steps.length === 0) return;
    this.lines.index = Math.max(0, Math.min(index, v.steps.length - 1));
    this.updateViews();
  }

  /** Highlights the lines of the current step in the editor and scrolls to them. */
  private highlightStep(): void {
    const v = this.linesView();
    const a = v && this.annotations.get(v.id);
    const st = v?.steps[v.index];
    for (const editor of vscode.window.visibleTextEditors) {
      if (!a || !v || v.loading || !st || this.relPath(editor.document.uri) !== a.anchor.file) {
        editor.setDecorations(this.stepDeco, []);
        continue;
      }
      const range = toVsRange({ startLine: st.range[0], endLine: st.range[1] });
      editor.setDecorations(this.stepDeco, [range]);
      editor.revealRange(range, vscode.TextEditorRevealType.InCenterIfOutsideViewport);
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

  private async setStatus(id: string, status: Status): Promise<void> {
    try {
      const updated = await this.backend.setStatus(id, status);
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

  async reveal(id: string): Promise<void> {
    const a = this.annotations.get(id);
    if (!a) return;
    const file = this.absUri(a.anchor.file);
    if (!fs.existsSync(file.fsPath)) {
      void vscode.window.showWarningMessage(t("Vergil: {0} no longer exists.", a.anchor.file));
      return;
    }
    const doc = await vscode.workspace.openTextDocument(file);
    const editor = await vscode.window.showTextDocument(doc, { preview: false });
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
    for (const th of this.threads.values()) th.dispose();
    this.comments.dispose();
    this.status.dispose();
    this.openDeco.dispose();
    this.staleDeco.dispose();
    this.stepDeco.dispose();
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
async function connectAgent(root: string, log: vscode.OutputChannel): Promise<void> {
  const pick = await vscode.window.showQuickPick(
    [
      { label: "Claude Code", description: t("installs the Vergil plugin"), id: "claude" as const },
      { label: "Codex CLI", description: t("installs the Vergil plugin"), id: "codex" as const },
    ],
    { title: t("Vergil: Connect an agent"), placeHolder: t("Which agent writes the code in this project?") },
  );
  if (!pick) return;
  const cli = pick.id;
  const version = await cliVersion(cli);
  if (!version) {
    const docs = t("Install {0}", pick.label);
    const url = cli === "claude" ? "https://code.claude.com/docs" : "https://developers.openai.com/codex/cli";
    const choice = await vscode.window.showErrorMessage(t("Vergil: the {0} command was not found. Install {1}, then connect again.", cli, pick.label), docs);
    if (choice === docs) void vscode.env.openExternal(vscode.Uri.parse(url));
    return;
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
    return;
  }
  // Codex asks before every MCP tool call unless the tool is allowed in its config.
  const config = path.join(process.env.CODEX_HOME || path.join(os.homedir(), ".codex"), "config.toml");
  const current = fs.existsSync(config) ? fs.readFileSync(config, "utf8") : undefined;
  const next = withCodexApproval(current);
  if (next !== undefined) {
    const allow = t("Allow");
    const choice = await vscode.window.showInformationMessage(
      t("Let Codex record explanations without asking each time? Vergil will add a setting for its annotate tool to {0}.", config),
      { modal: true, detail: t("annotate only writes explanations under .vergil/ in your project.") },
      allow,
    );
    if (choice === allow) {
      fs.mkdirSync(path.dirname(config), { recursive: true });
      fs.writeFileSync(config, next);
      log.appendLine(`connect: allowed annotate in ${config}`);
    }
  }
  void vscode.window.showInformationMessage(
    t("Vergil: when the install finishes, start Codex in this folder and trust the Vergil hooks when Codex asks: without them changes are not recorded.") + ignored,
  );
}

/** Commands get an annotation id from links, lenses and the sidebar. */
function idFrom(arg: unknown): string | undefined {
  return typeof arg === "string" ? arg : undefined;
}

function pickRoot(): string | undefined {
  const folders = vscode.workspace.workspaceFolders ?? [];
  const withData = folders.find((f) => fs.existsSync(path.join(f.uri.fsPath, ".vergil")));
  return (withData ?? folders[0])?.uri.fsPath;
}

export function activate(context: vscode.ExtensionContext): void {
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
  const vergil = new Vergil(root, backend, context.extensionUri, log);

  const refresh = debounce(() => void vergil.refreshAll(), 150);
  const pendingDocs = new Map<string, NodeJS.Timeout>();
  const resolveSoon = (doc: vscode.TextDocument) => {
    const key = doc.uri.toString();
    clearTimeout(pendingDocs.get(key));
    pendingDocs.set(key, setTimeout(() => void vergil.resolveDocument(doc), 300));
  };

  const watcher = vscode.workspace.createFileSystemWatcher(new vscode.RelativePattern(root, ".vergil/{annotations,prompts}/*.json"));
  context.subscriptions.push(
    log,
    backend,
    vergil,
    watcher,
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
    vscode.commands.registerCommand("vergil.lines", (arg?: unknown) => vergil.lineByLine(arg)),
    vscode.commands.registerCommand("vergil.detail", (arg?: unknown) => vergil.detail(arg)),
    vscode.commands.registerCommand("vergil.goToSymbol", (s: string, f: string, l: number) => vergil.goToSymbol(s, f, l)),
    vscode.commands.registerCommand("vergil.connect", () => connectAgent(root, log)),
    vscode.commands.registerCommand("vergil.refresh", () => vergil.refreshAll()),
    vscode.commands.registerCommand("vergil.restartBackend", () => {
      backend.restart();
      return vergil.refreshAll();
    }),
    vscode.workspace.onDidChangeConfiguration((e) => {
      if (e.affectsConfiguration("vergil.language") || e.affectsConfiguration("vergil.detail")) backend.restart();
    }),
    { dispose: () => pendingDocs.forEach((timer) => clearTimeout(timer)) },
  );
  void vergil.refreshAll();
}

export function deactivate(): void {}
