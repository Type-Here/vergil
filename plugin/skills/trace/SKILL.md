---
name: trace
description: Build a guided flow through the code (e.g. "checkout of an order") that the user can follow step by step in their IDE with Vergil, branches included.
argument-hint: "<flow to trace, e.g. checkout of an order>"
---
# Trace a flow

The user wants to follow this flow through the code: **$ARGUMENTS**

1. **Explore first.** Find where the flow starts (the entry point a user or a caller hits: a route, a command, a public method) and follow the calls it makes, reading the code as you go. Do not guess: every step must be code you have read.
2. **Pick the steps.** Usually 4 to 12: the functions, methods or types where something meaningful happens. Skip trivial getters and pass-through wrappers.
3. **Branch where the flow splits.** When behaviour diverges (a valid or an expired coupon, a cache hit or miss, an error path), give that step several next steps, each with a short `condition`, and continue each branch. On the step that branches, list in `branches` the lines where each path is taken: their exact text and a short label.
4. **Write for a reader.** Each step's `text`: one or two sentences on what happens there and why it matters for this flow, in the language the user writes to you in. Not a line-by-line explanation: the user can ask for that in the IDE.
5. **Call the `trace` tool once** (`mcp__plugin_vergil_vergil__trace`) with a short `title`, the user's request as `query`, and all the steps. Use symbols as declared (e.g. `OrderService.checkout`), never line numbers.

If `trace` reports steps it could not verify, fix the symbol names and call it again with the same title. Then reply in one or two sentences: the flow is ready in the Vergil sidebar.
