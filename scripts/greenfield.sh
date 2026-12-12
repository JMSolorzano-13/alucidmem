#!/usr/bin/env bash
# P7 greenfield pilot: a new small Go project follows the asdd role flow using
# only alucidmem, then "forgets" everything (fresh processes) and recovers.
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
BIN="${BIN:-$ROOT/bin/alucidmem}"
P="${P:-/tmp/am-green}"
rm -rf "$P"; mkdir -p "$P/internal/billing"; cd "$P"
git init -q .

cat > internal/billing/invoice.go <<'EOF'
package billing

// Total sums line amounts in cents.
func Total(lines []int64) int64 {
	var t int64
	for _, l := range lines {
		t += l
	}
	return t
}

func Round(cents int64) int64 { return cents }
EOF

"$BIN" init --project greenfield

# agrill handoff (planner reads it later)
"$BIN" save --type feature --topic epic/invoices --owner planner \
  --body 'goal=invoice totals with exact cents scope=billing package impact=mvp budget=3 fix-forward rounds open_questions=tax rounding'

# @architect
"$BIN" save --type adr --topic adr/storage --owner architect \
  --body 'ADR-001 storage: sqlite via modernc, no server. Reason: single binary, local-first.'
"$BIN" save --type quality_profile --topic quality/go --owner architect \
  --body 'global quality profile stack=go: stdlib first; errors explicit; no floats for money; table tests; funcs <60 lines'
"$BIN" save --type guardrail --topic guard/money --owner architect \
  --body $'DENY: float types in money code\nCHECK: ! grep -rE "float(32|64)" internal/billing'
"$BIN" save --type function_rule --topic rule/total --owner architect \
  --anchor 'internal/billing/invoice.go#Total' \
  --body 'Total must use integer cents only; overflow check before add'
"$BIN" handoff --epic invoices --role architect --task 'Design invoice totals' --next implementer \
  --inv 'gates never skipped | fix-forward | constitution=law'

# @implementer
"$BIN" handoff --epic invoices --role implementer --task 'Task 2 round totals' --step 'writing tests' --next review \
  --decision 'use decimal cents (int64), no floats' --decision 'use decimal rounding half-even' --file internal/billing/invoice.go

# --- simulated compaction: nothing in memory but the files; fresh processes ---
echo "--- recover after compaction"
"$BIN" pack --role implementer --epic invoices --query 'invoice total rounding' --budget 1200
echo "--- verify"
"$BIN" verify
echo "--- code changes under an anchor, then verify must flag drift"
cat >> internal/billing/invoice.go <<'EOF'

func Total2(lines []int64) int64 { return Total(lines) + 1 }
EOF
sed -i.bak 's/t += l/t += l * 1/' internal/billing/invoice.go && rm -f internal/billing/invoice.go.bak
"$BIN" verify || true
"$BIN" gc
"$BIN" gc --apply
"$BIN" touch rule/total
"$BIN" verify
"$BIN" eval run "$ROOT/evals/greenfield.json" --dir "$P"
