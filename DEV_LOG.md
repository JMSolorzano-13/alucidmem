# DEV_LOG

## [2026-12-12] - import sdd: canonical topics, no clobber, honest report (from 11-project adoption)
- Topics now `arch/overview` and `stack/main` (were `import/context_ai`, `tech_stack`). Constitution sections keyed by heading slug; ADR id keys only for the ADR file (fixes `constitution/adr-005`).
- Existing record with same topic whose source is not `.sdd-skill/` is kept (reported as skipped). Spec folders with only `bug.md` import as `bug/<id>`; non-directories under `specs/` ignored.
- Plan now has kinds record|epic|skipped|hint: grouped skipped files, truncation/tail notes, `.gamedev/.grill` sibling hints, header says dry run vs imported with counts.
- Not changed: plan/tasks/checklist stay unimported (reported only); projects imported before this keep their duplicates (`tech_stack`, `import/context_ai` superseded by hand).
Validation: `go vet ./... && go test ./...` ok (3 new tests); real run on copy of bevy-tetris .sdd-skill: 49 records, 8 skipped groups, 1 hint, verify 0.

## [2026-12-11] - alucidmem v0.2.0: native callers/refs, epic sizing, skill CHECK; external callers bridge removed
- Removed the optional external callers bridge (adapt package function, its test, docs; ADR-009). Added code layer level 2: `refs` table (path,line,name,enclosing,kind) in the SQLite cache, `code refs|callers NAME`, MCP `code_refs`/`code_callers` (read profile), coverage line on every answer; Go via go/ast, others lexical scanner.
- Epic fields size/impact/lane/budget/ft (validated, in `status`/`epics`/`pack`/MCP/CLI, inside the 800-tok cap). Skill: `CHECK:` line (verify error), `max_skills`=12 (save refuses new over cap, upsert allowed), `skills_over_cap` warn, skills in pack for planner/implementer/review/tester. `code comments` + `comment_tags` config.
- Accuracy (go test ./internal/code -run Accuracy): Go exact vs go/ast on this repo calls 2715/2715, refs 12406/12406, enclosing 2675/2675 (same parser: consistency check). Python lexical vs ast, 821 real files: calls P=100% R=100%, refs P=100% R=99.98%. Lexical scanner on Go source: calls P=98.7% R=100%, refs P=99.8% R=99.5%. TS/JS/Rust/GDScript: unmeasured (no external truth), confidence stays `probable`.
- Limit: name match without types; 16-49% of calls to project-defined names hit an ambiguous name (reported as `ambiguity=N`). Cost: iopen replica 163k refs, 41 MB cache, 0.9 s first index, 22 ms no-op.
- MCP schemas 820 -> ~1,010 tokens (11 tools). Version 0.2.0 (Makefile default, cli.Version).
Validation: `gofmt -l . && go vet ./... && go test -count=1 ./... && make build dist && bash scripts/pilot.sh` (4 evals still 10/10).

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
