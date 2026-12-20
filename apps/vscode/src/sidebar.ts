// The Vergil sidebar: a webview view that renders a SidebarState.
import * as vscode from "vscode";
import type { SidebarState, WebviewMessage } from "./logic";

export class Sidebar implements vscode.WebviewViewProvider {
  static readonly viewId = "vergil.session";
  private view: vscode.WebviewView | undefined;
  private last: SidebarState | undefined;

  constructor(
    private readonly extensionUri: vscode.Uri,
    private readonly onMessage: (m: WebviewMessage) => void,
  ) {}

  resolveWebviewView(view: vscode.WebviewView): void {
    this.view = view;
    const dist = vscode.Uri.joinPath(this.extensionUri, "dist");
    const media = vscode.Uri.joinPath(this.extensionUri, "media");
    view.webview.options = { enableScripts: true, localResourceRoots: [dist, media] };
    view.webview.html = this.html(view.webview, vscode.Uri.joinPath(dist, "webview.js"), vscode.Uri.joinPath(media, "sidebar.css"));
    view.webview.onDidReceiveMessage((m: WebviewMessage) => {
      if (m.type === "ready") this.flush();
      else this.onMessage(m);
    });
    view.onDidDispose(() => (this.view = undefined));
    view.onDidChangeVisibility(() => view.visible && this.flush());
  }

  update(state: SidebarState): void {
    this.last = state;
    this.flush();
  }

  /** Brings the sidebar into view without taking the focus from the editor. */
  show(): void {
    if (this.view) this.view.show(true);
    else void vscode.commands.executeCommand(`${Sidebar.viewId}.focus`);
  }

  private flush(): void {
    if (this.view && this.last) void this.view.webview.postMessage({ type: "state", state: this.last });
  }

  private html(webview: vscode.Webview, script: vscode.Uri, style: vscode.Uri): string {
    const nonce = Array.from({ length: 32 }, () => Math.floor(Math.random() * 36).toString(36)).join("");
    const csp = [
      "default-src 'none'",
      `style-src ${webview.cspSource}`,
      `script-src 'nonce-${nonce}'`,
      `font-src ${webview.cspSource}`,
    ].join("; ");
    return `<!DOCTYPE html>
<html lang="${vscode.env.language}">
<head>
<meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="${csp}">
<meta name="viewport" content="width=device-width, initial-scale=1">
<link rel="stylesheet" href="${webview.asWebviewUri(style)}">
</head>
<body>
<div id="root"></div>
<script nonce="${nonce}" src="${webview.asWebviewUri(script)}"></script>
</body>
</html>`;
  }
}
