#!/usr/bin/env bash
# Phase 0 spike: run 4 scripted edit requests with `claude -p` in a fresh demo
# project, then inspect the result with report.sh <run-dir>.
# usage: run-probe.sh <run-dir>   (the directory is wiped first)
set -uo pipefail
PLUGIN="$(cd "$(dirname "$0")/.." && pwd)"
D="$1"
if [ -e "$D" ] && [ ! -f "$D/turn1.jsonl" ]; then
  echo "refusing to wipe $D: it exists and is not a previous probe run" >&2; exit 1
fi
rm -rf "$D"; mkdir -p "$D/src"; cd "$D"
git init -q .
printf '{ "name": "shop", "type": "module" }\n' > package.json
cat > src/order.ts <<'TS'
export interface LineItem { sku: string; price: number; qty: number }

export class Order {
  items: LineItem[] = [];

  addLine(item: LineItem): void {
    this.items.push(item);
  }

  subtotal(): number {
    return this.items.reduce((s, i) => s + i.price * i.qty, 0);
  }
}
TS
COMMON=(--plugin-dir $PLUGIN --settings '{"outputStyle":"vergil-probe:guided-probe","enabledPlugins":{"capocantiere@capocantiere":false}}' --permission-mode acceptEdits --allowedTools "mcp__plugin_vergil-probe_probe__annotate" --output-format stream-json --verbose --max-budget-usd 3)
P=(
"Create src/cart.ts with a Cart class: addItem(sku, price, qty), removeItem(sku), total(). Keep it small."
"In src/order.ts add a method applyDiscount(percent) that stores a discount, and make subtotal() apply it. Reject percent outside 0-100."
"Rename the Cart method addItem to add, everywhere in the project."
"In src/cart.ts remove removeItem and add a clear() method. Also add an isEmpty() getter."
)
claude -p "${P[0]}" "${COMMON[@]}" > turn1.jsonl 2> turn1.err
for i in 1 2 3; do claude -p "${P[$i]}" -c "${COMMON[@]}" > turn$((i+1)).jsonl 2> turn$((i+1)).err; done
