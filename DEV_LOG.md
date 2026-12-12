# DEV_LOG

## [2026-12-11] - README and GitHub module path
- Module renamed to `github.com/JMSolorzano-13/alucidmem` (imports, Makefile ldflags) so `go install .../cmd/alucidmem@latest` works; remote `origin` added, nothing pushed.
- README.md added at user request (install, quick start, concepts, command reference, MCP setup, asdd/agrill contract, hygiene, team, security, config, measured results, limits).
Validation: `go vet ./... && go test -count=1 ./...`; README quick start replayed in a temp project.

## [2026-12-11] - alucidmem v0.1.0-dev: P0-P7 built and piloted
- Go CLI + MCP stdio server, 7.7 MB static binary, one dependency (modernc sqlite). Files are truth, SQLite FTS5 is a rebuildable cache.
- Active memory per epic (max 4 epics, 800 tok cap, immutable inv); 12 context types; code layer level 1 (symbols, hashes, anchors with drift detection).
- Hygiene: verify (15 checks), gc dry-run by default, archive never delete, bounded growth proven over 120 simulated specs.
- Pilot on 4 replicated real projects: resume 12,673 -> 1,488 tok (apgd), 9,806 -> 996 (iopen), 4,968 -> 595 (tequitl); rubric 18/18 tasks at 10/10 after fixing import chunking, budget reserve, STALE check.
- Limits: no LLM judge, TS/Rust extractors unmeasured on real corpora, tree-sitter/ctags spikes not run, Homebrew tap pending.
Validation: `go vet ./... && go test ./... && make dist && bash scripts/pilot.sh && bash scripts/greenfield.sh`
