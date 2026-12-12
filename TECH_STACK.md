# TECH_STACK

## Stack
- Go 1.26 (go.mod; toolchain auto-downloaded by Go >= 1.21). Stdlib first.
- Only dependency: `modernc.org/sqlite` (pure Go, FTS5 built in). No CGO, no Node, no Python, no Docker.
- MCP: hand-written JSON-RPC 2.0 over stdio (stdlib). Versions accepted: 2024-11-05, 2025-03-26, 2025-06-18, 2025-11-25.
- License MIT. Module `github.com/JMSolorzano-13/alucidmem`. Path: `/Users/jmsolorzano/SWE/_SKILLs/alucidmem`.

## Infrastructure (ports/URLs)
- none. Local binary. No daemon, no port, no network calls, no external tool executed.

## Authentication Flow
- none. Secrets are never stored: `save`/`handoff`/`import` reject or redact (`--redact`); `.env*`, `*.pem`, `id_rsa`, `.ssh/`, `.aws/`, credentials files are refused as anchor/source/file and skipped by the code indexer.

## Database Setup
- Source of truth: files in `.alucidmem/` (Markdown with `key: value` front matter; epics one file each).
- Derived cache: `.alucidmem/index/index.db` (SQLite WAL, FTS5), gitignored, rebuild with `alucidmem rebuild`.
- Config: `.alucidmem/config` (`schema_version`, `max_epics=4`, `active_cap_tokens=800`, `stale_days=90`, `active_ttl_days=14`, `max_guardrails=40`, `max_skills=12`, `log_max_lines=200`, `context_cap_tokens=60000`, `comment_tags=@sdd-,@asdd-,@human-debug`). Upgrade: `alucidmem migrate`.

## Common Commands
```
make build | make test | make vet | make dist | make pilot
alucidmem init --project NAME
alucidmem pack --role implementer --epic E --query "task words" --budget 1500
alucidmem handoff --epic E --role R --task T --next N [--decision D] [--file F]
alucidmem save --type T --topic K --owner R [--anchor path#sym] --body TEXT
alucidmem search WORDS | get KEY | touch KEY | status | epics | timeline
alucidmem code index | outline PATH | find NAME | refs NAME | callers NAME | comments [PATH...]
alucidmem handoff ... [--size trivial|normal|major] [--impact poc|mvp|prod|client-small|client-large|strategic] [--lane none|seq|parallel] [--budget TEXT<=60] [--ft yes|no]
alucidmem verify | gc [--apply] | purge-archive --days N --apply --yes | rebuild | migrate
alucidmem import sdd PATH/.sdd-skill [--apply] | export --to md|json|engram
alucidmem setup claude-code|cursor|grok|antigravity|opencode|instructions [--apply]
alucidmem mcp --profile read|work|full
alucidmem eval run evals/NAME.json --dir PROJECT
scripts/pilot.sh      replicate 4 real projects in /tmp, import, eval
scripts/greenfield.sh new project flow + compaction recovery + drift
```
- Tests: `go test ./...` (store, code extractors, hygiene simulation of 120 specs, git merge of two branches, 10k-record performance, MCP protocol, CLI sessions across tools).
- Roles for `pack`: planner architect implementer review tester sentinel. Skills are in the pack of planner, architect, implementer, review, tester.
- Version 0.2.0 (`Makefile` default, `internal/cli.Version`). Cache tables: recs, rec_fts, codefiles, symbols, refs (kind call|ref), meta (`code_layer`).
- Accuracy tests: `go test ./internal/code -run Accuracy -v` (needs `python3` for the Python part; `ALUCIDMEM_TEST_PYDIR` scores a real corpus).
- Pending decisions: repository private or public; Homebrew tap; code layer level 3 diff impact (deferred, see ADR-004 and ADR-009).
