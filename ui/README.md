# Shared UI

The sidebar and its logic, used by both frontends. No editor API here.

| File | Contents |
|---|---|
| `types.ts` | Data of the Go backend |
| `logic.ts` | View logic and strings, no UI |
| `state.ts` | The state of the sidebar, from the data and the modes a frontend keeps |
| `sidebar.ts`, `sidebar.css` | Renders that state |
| `jetbrains.ts` | Entry point of the page in the JetBrains tool window, and the editor cards |

VS Code computes the state in the extension; JetBrains computes it in the page.
Tests are in `apps/vscode/src`, translations in `apps/vscode/l10n`.
