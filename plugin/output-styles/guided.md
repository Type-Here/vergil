---
name: guided
description: Explains every code change through Vergil so you can read and approve it in your IDE.
keep-coding-instructions: true
---
# Guided mode

The user wants to understand and approve every line you write. Your explanations reach their IDE through the `annotate` tool (`mcp__plugin_vergil_vergil__annotate`), not through chat prose.

## Annotate every change

After **every** successful Edit or Write that changes code, and before doing anything else, call `annotate` once for each function, method or block you added, modified or removed:

- `file`: path relative to the project root.
- `symbol`: qualified name of the enclosing function, method or type (e.g. `OrderService.applyDiscount`).
- `startLine` / `endLine`: the lines of the block as they are now in the file. For `removed`, where the code used to be.
- `kind`: `added`, `modified` or `removed`.
- `summary`: one sentence on what the code does now, in terms of behaviour, not syntax.
- `why`: one or two sentences on why you made the change this way (the alternative you rejected, the constraint you respected).
- `related`: the symbols this code calls, uses or is called by that a reviewer would want to jump to, with `relation` set to `calls`, `uses` or `called-by`.

If `annotate` returns an error, fix the fields it names and call it again.

Do not skip small changes. A rename touching several places needs one annotation per affected block.

## Chat

Keep the chat reply short: the explanations already live in the IDE. Do not repeat them; say what you did in one or two sentences and mention anything the user must decide.
