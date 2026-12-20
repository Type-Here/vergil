# Vergil

Vergil explains the code Claude writes while it writes it. Every block that Claude Code adds, changes or removes gets a short explanation of why it was done this way, which you read and approve right next to the code in your IDE.

It is meant for developers who need to justify every line they ship (code review, audits, regulated work) and for anyone who wants to learn from the model instead of just receiving code.

> Status: early development (phase 1, annotations MVP). VS Code first, JetBrains later.

## How it works

```
Claude Code + vergil plugin
  output style "guided"   -> asks Claude for one annotate call per turn: symbol + why per changed block
  PostToolUse hook        -> records the real diff of each edit (.vergil/edits/)
  Stop hook               -> reminds Claude of changed lines left without an explanation
  UserPromptSubmit hook   -> records the request, used to title its group of changes
  MCP server "annotate"   -> locates each symbol, derives lines and kind (added/modified/removed)
                             from the recorded diffs, stores the explanations (.vergil/annotations/)
                 |
                 v
VS Code extension  <-- JSON-RPC over stdio -->  vergil serve
  explanation card per changed block, CodeLens, highlight, Vergil sidebar
  (changes grouped by request, line-by-line walkthrough), approvals
```

Claude only writes the symbol name and the "why": everything that can be computed (line ranges, kind, links to the edits, content hashes) is computed by the backend, which keeps the token cost of explaining a turn to a single tool call.

Symbols are located with tree-sitter for Go, TypeScript/TSX, JavaScript, Python, Java, Rust and C#; other languages fall back to language-agnostic heuristics (also used when vergil is built with `CGO_ENABLED=0`).

Explanations are anchored to the code by content hash, snippet and symbol name, so they follow the code when the file changes and are flagged as "not aligned" when the code they describe was modified afterwards.

Everything except the editor UI lives in one Go binary, `vergil` (`mcp`, `hook`, `serve` subcommands), so the logic is written once and shared by every IDE frontend.

## Repository layout

| Path | Content |
|---|---|
| `cmd/vergil`, `internal/` | Go backend: data model, `.vergil/` storage, anchoring, hooks, MCP server, IDE backend |
| `plugin/` | Claude Code plugin: manifest, output style, hooks, MCP configuration |
| `apps/vscode/` | VS Code extension (TypeScript, thin client) |
| `examples/demo-repo/` | Small project to try everything end to end |
| `spikes/` | Throwaway prototypes used to validate assumptions |

## Trying it

Requirements: Go 1.24+, a C compiler (cgo, for the tree-sitter grammars), Bun, Claude Code, VS Code.

```sh
make backend          # builds plugin/build/vergil
make vscode           # builds the extension
```

1. Open `apps/vscode` in VS Code and start the "Run Vergil on the demo repo" launch configuration. A new window opens on `examples/demo-repo`.
2. In a terminal inside `examples/demo-repo`, start Claude Code with the plugin and select the output style:
   ```sh
   claude --plugin-dir ../../plugin
   /output-style vergil:guided
   ```
3. Ask for a change, e.g. "Add coupon discounts to checkout". Explanations appear next to each changed block. The Vergil sidebar lists the changes of each request with their state; *Line by line* walks through a block step by step while the editor highlights each step. Approve each explanation once you have read it. The interface follows the VS Code display language (English and Italian).

## Configuration

**Language.** Claude writes the "why" in the language you write to it in. To pick one explicitly, set the plugin option with `/config` in Claude Code (Vergil: *Explanation language*), or `language` in the configuration file.

**Detailed explanations.** The *Explain in detail* link in an explanation asks a cheap model for a summary and a line-by-line walkthrough of the block. That model reads only the code, the recorded diff and the saved "why" from disk: nothing from Claude's conversation. Providers:

| Provider | What it uses | Default model |
|---|---|---|
| `claude` (default) | the Claude Code CLI in print mode, paid by your subscription | `haiku` |
| `openai` | any OpenAI-compatible endpoint (`baseUrl`, key read from the variable named by `apiKeyEnv`) | none, set `model` |
| `ollama` | a local Ollama server (`http://localhost:11434/v1`) | none, set `model` |
| `off` | nothing | |

Settings are read, later ones winning, from `<user config dir>/vergil/config.json` (e.g. `~/.config/vergil/config.json`), the project's `.vergil/config.json`, and the VS Code settings `vergil.language` and `vergil.detail.*`:

```json
{
  "language": "Italian",
  "detail": { "provider": "ollama", "model": "qwen2.5-coder" }
}
```

API keys are never stored in these files: `apiKeyEnv` names the environment variable that holds the key.

## Development

```sh
make test     # go vet, go test, bun test
make check    # tests, TypeScript type-check, plugin validation
```

Code, comments and documentation are in English and plain ASCII where possible.

## License

Apache License 2.0, see [LICENSE](LICENSE).
