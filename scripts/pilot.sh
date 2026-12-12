#!/usr/bin/env bash
# P7 pilot: replicate real projects into /tmp (originals are never touched),
# import their .sdd-skill into alucidmem, index code, and run the evals.
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
BIN="${BIN:-$ROOT/bin/alucidmem}"
OUT="${OUT:-/tmp/am-pilot}"
SRC="${SRC:-$HOME/SWE}"

proj_path() {
  case "$1" in
    apgd) echo "odoo/apelsa/apgd_temp" ;;
    tequitl) echo "odoo/tequitl20/odoo/addons/tequitl-sat-documents" ;;
    iopen) echo "odoo/iopen/code_iopendeployer" ;;
    gosat) echo "sg/go-sat-carta" ;;
  esac
}

rm -rf "$OUT"; mkdir -p "$OUT"
for name in apgd tequitl iopen gosat; do
  rel="$(proj_path "$name")"
  echo "== replica $name <- $rel"
  rsync -a --max-size=1m \
    --exclude='.git' --exclude='node_modules' --exclude='venv' --exclude='.venv' --exclude='__pycache__' \
    --exclude='.alucidmem' --exclude='*.sqlite' --exclude='*.db' --exclude='*.zip' --exclude='*.pdf' \
    "$SRC/$rel/" "$OUT/$name/"
  (cd "$OUT/$name" && "$BIN" init --project "$name" >/dev/null \
    && "$BIN" import sdd .sdd-skill --apply | tail -3 \
    && "$BIN" code index)
done
for name in apgd tequitl iopen gosat; do
  echo "== eval $name"
  "$BIN" eval run "$ROOT/evals/$name.json" --dir "$OUT/$name"
done
