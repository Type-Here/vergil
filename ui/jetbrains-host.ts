// Imported before sidebar.ts: gives it the messaging of the JetBrains page.
// window.vergilPost is defined by the plugin (Page.kt).
declare global {
  interface Window {
    vergilPost(json: string): void;
  }
}
(globalThis as unknown as { acquireVsCodeApi: unknown }).acquireVsCodeApi = () => ({
  postMessage: (m: unknown) => window.vergilPost(JSON.stringify(m)),
});
export {};
