// Vergil for VS Code: a thin frontend over the `vergil serve` backend.
import * as fs from "node:fs";
import * as path from "node:path";
import * as vscode from "vscode";
import { Backend, findBackend } from "./backend";
import { escapeMd, explanationMarkdown, groupSessions, settingsEnv, nextAnnotation, positionInSession, progress, type Session } from "./logic";
import type { Annotation, Resolved, Status } from "./types";

const ENABLED_COMMANDS = ["vergil.approve", "vergil.unapprove", "vergil.next", "vergil.goToSymbol", "vergil.detail"];


function debounce<A extends unknown[]>(fn: (...a: A) => void, ms: number): (...a: A) => void {
  let t: NodeJS.Timeout | undefined;
  return (...a: A) => {
    clearTimeout(t);
    t = setTimeout(() => fn(...a), ms);
  };
}

function toVsRange(r: { startLine: number; endLine: number }): vscode.Range {
  return new vscode.Range(r.startLine - 1, 0, r.endLine - 1, Number.MAX_SAFE_INTEGER);
}

type Node = { kind: "session"; session: Session; latest: boolean } | { kind: "annotation"; annotation: Annotation };

class Vergil implements vscode.TreeDataProvider<Node>, vscode.CodeLensProvider {
  private annotations = new Map<string, Annotation>();
  private sessions: Session[] = [];
  /** Resolved positions per project-relative file. */
  private resolved = new Map<string, Map<string, Resolved>>();
  private threads = new Map<string, vscode.CommentThread>();
  private currentId: string | undefined;

  private readonly treeChanged = new vscode.EventEmitter<Node | undefined>();
  readonly onDidChangeTreeData = this.treeChanged.event;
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

  constructor(
    private readonly root: string,
    private readonly backend: Backend,
    private readonly extensionUri: vscode.Uri,
    private readonly log: vscode.OutputChannel,
  ) {
    this.status.command = "vergil.next";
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

  async refreshAll(): Promise<void> {
    try {
      const list = await this.backend.list();
      this.annotations = new Map(list.map((a) => [a.id, a]));
      this.sessions = groupSessions(list);
    } catch (e) {
      this.log.appendLine(`list failed: ${(e as Error).message}`);
      return;
    }
    for (const [id, thread] of this.threads) {
      if (!this.annotations.has(id)) {
        thread.dispose();
        this.threads.delete(id);
      }
    }
    const docs = new Set(vscode.window.visibleTextEditors.map((e) => e.document));
    for (const doc of vscode.workspace.textDocuments) docs.add(doc);
    await Promise.all([...docs].map((d) => this.resolveDocument(d)));
    this.treeChanged.fire(undefined);
    this.updateStatus();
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
      this.log.appendLine(`resolve ${rel} failed: ${(e as Error).message}`);
      return;
    }
    this.render(rel, doc);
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
      explanationMarkdown(a, { state: r.state, range: r.range, position: positionInSession(this.sessions, a.id) }),
      true,
    );
    body.isTrusted = { enabledCommands: ENABLED_COMMANDS };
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
    thread.label = a.status === "approved" ? "Vergil \u00b7 approved" : "Vergil";
  }

  private updateStatus(): void {
    const latest = this.sessions[0];
    if (!latest) {
      this.status.hide();
      return;
    }
    const open = latest.annotations.filter((a) => a.status !== "approved").length;
    this.status.text = open ? `$(eye) Vergil \u00b7 ${open} to approve` : "$(pass) Vergil \u00b7 all approved";
    this.status.tooltip = "Go to the next explanation to read";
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
          ? "$(warning) Vergil: code changed since the explanation"
          : a.status === "approved"
            ? "$(pass-filled) Vergil: approved"
            : "Vergil: explanation ready";
      lenses.push(new vscode.CodeLens(at, { title, command: "vergil.toggle", arguments: [a.id] }));
      if (a.status !== "approved") lenses.push(new vscode.CodeLens(at, { title: "Approve", command: "vergil.approve", arguments: [a.id] }));
    }
    return lenses;
  }

  // ---- tree -------------------------------------------------------------

  getChildren(node?: Node): Node[] {
    if (!node) return this.sessions.map((session, i) => ({ kind: "session", session, latest: i === 0 }));
    if (node.kind === "session") return node.session.annotations.map((annotation) => ({ kind: "annotation", annotation }));
    return [];
  }

  getTreeItem(node: Node): vscode.TreeItem {
    if (node.kind === "session") {
      const p = progress(node.session);
      const label = node.latest ? "Current session" : `Session of ${new Date(node.session.startedAt).toLocaleString()}`;
      const item = new vscode.TreeItem(
        label,
        node.latest ? vscode.TreeItemCollapsibleState.Expanded : vscode.TreeItemCollapsibleState.Collapsed,
      );
      item.description = `${p.approved} of ${p.total} approved`;
      item.id = `session:${node.session.id}`;
      return item;
    }
    const a = node.annotation;
    const r = this.resolved.get(a.anchor.file)?.get(a.id);
    const item = new vscode.TreeItem(a.anchor.symbol ?? a.anchor.file);
    item.id = a.id;
    const statusText = r && r.state !== "aligned" ? "not aligned" : { pending: "to read", read: "read", approved: "approved" }[a.status];
    item.description = `${path.posix.basename(a.anchor.file)} \u00b7 ${a.kind} \u00b7 ${statusText}`;
    item.tooltip = new vscode.MarkdownString(`**${a.anchor.file}**\n\n${escapeMd(a.summary ?? a.why ?? "")}`);
    item.iconPath =
      r && r.state !== "aligned"
        ? new vscode.ThemeIcon("warning", new vscode.ThemeColor("vergil.stale"))
        : a.status === "approved"
          ? new vscode.ThemeIcon("pass-filled", new vscode.ThemeColor("vergil.approved"))
          : new vscode.ThemeIcon(a.status === "read" ? "circle-large-outline" : "circle-outline", new vscode.ThemeColor("vergil.accent"));
    item.contextValue = a.status === "approved" ? "annotation.approved" : "annotation.open";
    item.command = { command: "vergil.reveal", title: "Show Explanation", arguments: [a.id] };
    return item;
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
      this.sessions = groupSessions([...this.annotations.values()]);
    } catch (e) {
      void vscode.window.showErrorMessage(`Vergil: could not update the explanation (${(e as Error).message})`);
      return;
    }
    const a = this.annotations.get(id);
    const doc = a && vscode.workspace.textDocuments.find((d) => this.relPath(d.uri) === a.anchor.file);
    if (a && doc) this.render(a.anchor.file, doc);
    this.treeChanged.fire(undefined);
    this.updateStatus();
  }

  async reveal(id: string): Promise<void> {
    const a = this.annotations.get(id);
    if (!a) return;
    const file = this.absUri(a.anchor.file);
    if (!fs.existsSync(file.fsPath)) {
      void vscode.window.showWarningMessage(`Vergil: ${a.anchor.file} no longer exists.`);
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
    if (r?.state === "lost") void vscode.window.showWarningMessage("Vergil: the explained code can no longer be found.");
    if (a.status === "pending") await this.setStatus(id, "read");
  }

  async toggle(id: string): Promise<void> {
    const thread = this.threads.get(id);
    if (thread?.collapsibleState === vscode.CommentThreadCollapsibleState.Expanded) {
      this.setCurrent(undefined);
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

  async approve(arg?: unknown): Promise<void> {
    const id = idFrom(arg) ?? this.contextId();
    if (!id) {
      void vscode.window.showInformationMessage("Vergil: place the cursor in an explained block, or pick one in the Session view.");
      return;
    }
    await this.setStatus(id, "approved");
  }

  async detail(arg?: unknown): Promise<void> {
    const id = idFrom(arg) ?? this.contextId();
    if (!id) {
      void vscode.window.showInformationMessage("Vergil: place the cursor in an explained block, or pick one in the Session view.");
      return;
    }
    const a = this.annotations.get(id);
    const name = a?.anchor.symbol ?? a?.anchor.file ?? "block";
    try {
      await vscode.window.withProgress(
        { location: vscode.ProgressLocation.Notification, title: `Vergil: explaining ${name} in detail...` },
        () => this.backend.detail(id),
      );
      this.currentId = id;
      await this.refreshAll();
      await this.reveal(id);
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      this.log.appendLine(`detail ${id}: ${msg}`);
      const choice = await vscode.window.showErrorMessage(`Vergil: could not explain ${name}: ${msg}`, "Open Settings", "Show Log");
      if (choice === "Open Settings") void vscode.commands.executeCommand("workbench.action.openSettings", "vergil.detail");
      if (choice === "Show Log") this.log.show();
    }
  }

  async unapprove(arg?: unknown): Promise<void> {
    const id = idFrom(arg) ?? this.contextId();
    if (id) await this.setStatus(id, "read");
  }

  async next(arg?: unknown): Promise<void> {
    const a = nextAnnotation(this.sessions, idFrom(arg) ?? this.currentId);
    if (!a) {
      void vscode.window.showInformationMessage("Vergil: every explanation of this session is approved.");
      return;
    }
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
      void vscode.window.showWarningMessage(`Vergil: symbol ${symbol} not found.`);
      return;
    }
    await vscode.window.showTextDocument(best.location.uri, { selection: best.location.range, preview: true });
  }

  dispose(): void {
    for (const t of this.threads.values()) t.dispose();
    this.comments.dispose();
    this.status.dispose();
    this.openDeco.dispose();
    this.staleDeco.dispose();
  }
}

/** Commands get either an id (links, lenses) or a tree node (context menus). */
function idFrom(arg: unknown): string | undefined {
  if (typeof arg === "string") return arg;
  if (arg && typeof arg === "object" && "annotation" in arg) return (arg as { annotation: Annotation }).annotation.id;
  return undefined;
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
    (message) => {
      void vscode.window
        .showErrorMessage(`Vergil: ${message}. Build it with "make backend" or set vergil.backendPath.`, "Open Settings", "Show Log")
        .then((choice) => {
          if (choice === "Open Settings") void vscode.commands.executeCommand("workbench.action.openSettings", "vergil.backendPath");
          if (choice === "Show Log") log.show();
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

  const watcher = vscode.workspace.createFileSystemWatcher(new vscode.RelativePattern(root, ".vergil/annotations/*.json"));
  context.subscriptions.push(
    log,
    backend,
    vergil,
    watcher,
    watcher.onDidCreate(refresh),
    watcher.onDidChange(refresh),
    watcher.onDidDelete(refresh),
    vscode.window.registerTreeDataProvider("vergil.session", vergil),
    vscode.languages.registerCodeLensProvider({ scheme: "file" }, vergil),
    vscode.workspace.onDidOpenTextDocument((d) => void vergil.resolveDocument(d)),
    vscode.workspace.onDidChangeTextDocument((e) => resolveSoon(e.document)),
    vscode.window.onDidChangeVisibleTextEditors((eds) => eds.forEach((e) => void vergil.resolveDocument(e.document))),
    vscode.commands.registerCommand("vergil.reveal", (id: string) => vergil.reveal(id)),
    vscode.commands.registerCommand("vergil.toggle", (id: string) => vergil.toggle(id)),
    vscode.commands.registerCommand("vergil.approve", (arg?: unknown) => vergil.approve(arg)),
    vscode.commands.registerCommand("vergil.unapprove", (arg?: unknown) => vergil.unapprove(arg)),
    vscode.commands.registerCommand("vergil.next", (arg?: unknown) => vergil.next(arg)),
    vscode.commands.registerCommand("vergil.goToSymbol", (s: string, f: string, l: number) => vergil.goToSymbol(s, f, l)),
    vscode.commands.registerCommand("vergil.detail", (arg?: unknown) => vergil.detail(arg)),
    vscode.commands.registerCommand("vergil.refresh", () => vergil.refreshAll()),
    vscode.workspace.onDidChangeConfiguration((e) => {
      if (e.affectsConfiguration("vergil.language") || e.affectsConfiguration("vergil.detail")) backend.restart();
    }),
    vscode.commands.registerCommand("vergil.restartBackend", () => {
      backend.restart();
      return vergil.refreshAll();
    }),
    { dispose: () => pendingDocs.forEach((t) => clearTimeout(t)) },
  );
  void vergil.refreshAll();
}

export function deactivate(): void {}
