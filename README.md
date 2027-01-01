# Vergil

Vergil explains the code your coding agent writes while it writes it. Every block that Claude Code or Codex CLI adds, changes or removes gets a short explanation of why it was done this way, which you read and approve right next to the code in your IDE.

It is meant for developers who need to justify every line they ship (code review, audits, regulated work) and for anyone who wants to learn from the model instead of just receiving code.

> Status: early development. VS Code and JetBrains IDEs (2025.3 or later).

## How it works

```
Claude Code + vergil plugin
  output style "guided"   -> asks Claude for one annotate call per turn: symbol + why per changed block
  PostToolUse hook        -> records the real diff of each edit (.vergil/edits/), including
                             Codex apply_patch and files changed by shell commands (git)
  Stop hook               -> reminds Claude of changed lines left without an explanation
  UserPromptSubmit hook   -> records the request, used to title its group of changes
  skill /vergil:trace     -> asks the agent for a guided flow through the code (trace tool)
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
| `plugin/` | Claude Code plugin: manifest, output style, hooks, MCP configuration, launcher (`bin/`) |
| `.claude-plugin/` | Plugin marketplace manifest: this repository is a Claude Code marketplace |
| `scripts/`, `.github/workflows/` | Version check, notices, VSIX and JetBrains packaging, CI and release workflows |
| `apps/vscode/` | VS Code extension (TypeScript, thin client) |
| `apps/jetbrains/` | JetBrains plugin (Kotlin, thin client) |
| `ui/` | Sidebar and view logic shared by both |
| `examples/demo-repo/` | Small project to try everything end to end |
| `spikes/` | Throwaway prototypes used to validate assumptions |

## Install

Vergil has two parts: the IDE extension, which shows the explanations, and the Claude Code plugin, which makes Claude write them.

1. **VS Code extension.** Download `vergil-<version>-<platform>.vsix` for your platform (`linux-x64`, `linux-arm64`, `darwin-arm64`, `darwin-x64`, `win32-x64`) from the [latest release](https://github.com/Type-Here/vergil/releases/latest) and install it:
   ```sh
   code --install-extension vergil-<version>-<platform>.vsix
   ```
   The extension bundles the `vergil` backend for that platform.

   **JetBrains IDEs** (2025.3 or later). Download `vergil-jetbrains-<version>-<platform>.zip` from the same page and install it with *Settings > Plugins > gear icon > Install Plugin from Disk*. Commands are in *Tools > Vergil*, settings in *Settings > Tools > Vergil*.
2. **Claude Code plugin.** In the IDE, run **Connect an Agent** (also offered by the empty Vergil sidebar), or install it yourself:
   ```sh
   claude plugin install vergil --marketplace Type-Here/vergil
   ```
   On Claude Code versions before 2.1.292: `claude plugin marketplace add Type-Here/vergil`, then `claude plugin install vergil@vergil`. On first use the plugin downloads the `vergil` binary of its version from the GitHub release and checks it against the release's `SHA256SUMS`.
   **Codex CLI.** The same plugin works in Codex: run **Vergil: Connect an Agent** and pick Codex CLI, or `codex plugin marketplace add Type-Here/vergil` and `codex plugin add vergil@vergil`. Codex asks before every MCP tool call unless the tool is allowed; *Connect an Agent* offers to add this to `~/.codex/config.toml`:
   ```toml
   [plugins."vergil@vergil".mcp_servers.vergil.tools.annotate]
   approval_mode = "approve"
   ```
   Trust the Vergil hooks when Codex asks: without them, changes are not recorded.
3. Start Claude Code (or Codex) in your project and ask for a change. The plugin tells Claude to explain each turn's changes; `/output-style vergil:guided` additionally keeps the chat replies short.

Explanations are stored in `.vergil/` in your project. *Connect an Agent* adds it to `.gitignore`. To share explanations and flows with your team, use *Team* in the sidebar's Setup: it versions `.vergil/annotations/`, `.vergil/traces/` and `.vergil/config.json`, while your requests (which may say private things), raw edits, caches and the IDE state stay local.

## Trying it from source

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

**What to check first.** The agent can tag up to two blocks per turn with what you should verify, and one sentence that says what exactly: *assumption*, *edge case*, *security*, *changes behavior*, *debatable choice*, *incomplete*. Tagged blocks come first in the sidebar, together with removed code and large changes; the ones Vergil or the agent judged obvious are folded at the end, with their own *Approve all*. Filters list only what is left to read, to verify, or no longer aligned with the code. *Approve all* on a request asks first if a tagged block was never opened. Each approval keeps its date and your git user name (`approvedAt`, `approvedBy`); if you share explanations with your team, those are shared too.

**Step mode.** Turn on the switch at the top of the Vergil sidebar and the agent stops after each change. The change opens in the editor with its explanation; *Approve and continue* lets the agent go on, *Ask for a correction* sends it your message right away, without going through the chat. The plugin's hooks enforce it: an edit is refused while the one before it is unexplained, and held while it is unapproved. A shell command that changes files is noticed only after it ran, so it holds the next edit, not itself. The mode is off by default, belongs to the project folder, and applies only while the IDE is open.

**Guided flows.** Ask your agent for a flow through the code, e.g. `/vergil:trace "checkout of an order"` in Claude Code, or click *New flow* in the sidebar and say what to follow: Vergil runs Claude Code in the background, with its editing tools off (this uses your Claude plan, like any other request). The agent explores the code and records the flow with the `trace` tool; Vergil locates and verifies every step. Open it from *Saved flows* in the sidebar: a map of the steps with their branches, a card next to each step's code with the branches to choose from, branch labels on the lines where the flow splits, Back, and *Export to CodeTour* for the path you followed. *Import from CodeTour* turns existing `.tours/*.tour` files into flows; importing a tour again updates its flow, and a tour exported from a flow opens that flow. The demo repository ships three flows (`examples/demo-repo/.vergil/traces/`) and their CodeTour exports (`.tours/`).

More ways to read the code:
- **Why is this here?** (editor context menu): every saved "why" about the code at the cursor, from any session, newest first: the change, what you had asked, what to check, who approved it and whether the code changed since. It follows the function or type by name, so a rename made by hand breaks the thread.
- **Go to:** each explanation links the symbols its block calls and the places that call it, computed by the backend from a tree-sitter index of the project.
- **Explain This Function** (editor context menu, or the sparkle next to a linked symbol): a line-by-line walkthrough of any function, also unchanged ones, cached by content.
- **Overview:** the big picture between one block and a whole flow. *Overview* next to each request in the sidebar explains its changes together: what they do as a whole, then each changed function in reading order with its part in the whole. *Overview of the Type or File at the Cursor* (editor context menu) and *Overview of This File* (explorer) do the same for any code. Written by the detail model from the code, the saved "why"s and the calls between the parts found by the parser; cached by content.
- **Export to Markdown:** next to each request in the sidebar. Opens the explanations as a Markdown document, grouped by file, and copies it: ready for a pull request description.
- **Remove explanations:** one at a time (the trash icon on the comment in the editor, or the `x` next to it in the sidebar), every explanation of a request (*Remove* next to the request in the sidebar), or every explanation in a file (*Remove the Explanations in This File*, in the explorer menu or the command palette). Vergil asks first; the code and the recorded edits stay as they are.
- **Quiz me:** a multiple-choice question about what a changed block does, written by the detail model when you ask for it. Answer it in the sidebar to see whether you were right, why, and the lines that show it; *Another question* asks about something else. It is optional and off by default (turn it on in the sidebar's Setup or with `vergil.quiz`): approval never depends on it.
- **Question about this line:** in the line-by-line mode, ask about the current step; the answer is kept with the explanation.
- **Setup** (bottom of the Vergil sidebar): which agents are connected, the effective language, explanation level and detail model with where they are set, and a test of the detail model. Until an agent writes its first explanation, a checklist (also in the empty sidebar) shows how far it got: plugin installed, agent seen in this project, MCP server running, first explanation. When the chain breaks it says where and what to do, and it offers to update a plugin older than the extension. It reads traces the hooks and the MCP server leave in `.vergil/state/agents.json` while they work: nothing is sent and no tokens are spent.
- **Keyboard:** `Ctrl+Alt+V` (`Cmd+Alt+V` on macOS), then `N`/`P` next/previous explanation, `A` approve, `L` line by line, `E` explain the function at the cursor, `W` why is this here, `O` overview of the type or file at the cursor, `Down`/`Up` next/previous step. In JetBrains IDEs the prefix is `Ctrl+Alt+G`.

## Configuration

**Language.** Claude writes the "why" in the language you write to it in. To pick one explicitly, set the plugin option with `/config` in Claude Code (Vergil: *Explanation language*), or `language` in the configuration file.

**Explanation level.** *Explanations* in the sidebar's Setup (or `explanations` in the configuration file) chooses which changes Claude explains:

| Level | What Claude explains |
|---|---|
| `always` (default) | every change, imports included |
| `essential` | only what is not obvious: Vergil never asks about imports, comments or whitespace, and Claude skips what it judges obvious (renames, constants, simple calls). Fewer tokens. |
| `off` | nothing, unless you ask |

The level is read at every request, so changing it needs no restart. Whatever Claude skips, Vergil still lists in the sidebar, marked as not explained, with *Line by line* (and *Quiz me*, when on) available. In step mode every change is explained.

**Whys to the agent.** Off by default. When on (*Whys to the agent* in the sidebar's Setup, or `"whysToAgent": "on"` in the configuration file), an edit that changes a block with a "why" you approved hands that "why" to the agent, so it can notice when it is undoing a decision. Only whys that still match the code exactly, never those of the same session, at most four per edit and once per function and session; the edit is never blocked. In Claude Code the note arrives with the result of the edit, so the agent corrects it afterwards. The agent also gets a `why` tool to read the saved explanations of a file before changing it, after a restart; in Codex the tool needs the setting in the user's configuration file, since its server starts outside the project.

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
  "explanations": "essential",
  "detail": { "provider": "ollama", "model": "qwen2.5-coder" }
}
```

API keys are never stored in these files: `apiKeyEnv` names the environment variable that holds the key.

## Development

```sh
make test     # go vet, go test, bun test
make check    # tests, TypeScript type-check, version and plugin validation
make jetbrains   # test and build the JetBrains plugin (LOCAL_IDE=<path> uses an installed IDE)
make release-local   # binary, SHA256SUMS and VSIX for this platform in dist/release
```

**Releasing.** Set the same version in `plugin/.claude-plugin/plugin.json` and `apps/vscode/package.json` (`scripts/version.sh` checks them), regenerate the notices if dependencies changed (`make notices`), commit, then push a tag `v<version>`. The release workflow builds and tests every platform and publishes the binaries, the VSIX files, the JetBrains packages and `SHA256SUMS`. A tag `v<version>-rc.<n>` rehearses the release: same files, published as a prerelease. Push the tag together with the version bump: until the release exists, the plugin launcher of that version cannot download its binary.

Code, comments and documentation are in English and plain ASCII where possible.

## License

Apache License 2.0, see [LICENSE](LICENSE).
