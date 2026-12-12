# ARCHITECTURE_ADR

Scope: why alucidmem is built this way. Agent-facing text is terse (key=value). Contract v0 is at the end.

## ADR-001 Build, do not adopt (2026-12-11)
- decision: build own memory in Go. engram stays a design reference and an export target.
- P0 facts (17 projects with `.sdd-skill/` under ~/SWE):
  - `.sdd-skill/` size: 120 KB to 2.4 MB per project; 26 to 193 files; role prompts copied per project (21,660 bytes each).
  - resume load of old flow (state.md + context_ai.md + active spec files + implementer prompt): median ~3,100 tokens without active spec; 8,900 to 12,700 tokens with active spec (sprint-swiftbar 8,863; apgd_temp 12,673; code_iopendeployer 9,806).
  - language mix of those projects: Python dominant (Odoo: 2,765 / 4,757 / 3,430 files), then Go, TS/JS, Rust, GDScript. Bash and Markdown are common but not code-indexed.
  - engram: Go binary, SQLite+FTS5 in `~/.engram`, MCP tools (27), topic_key upsert, Git sync chunks. Memory lives outside the repo. `mem_save` args verified in DOCS.md: title, type(decision|architecture|bugfix|pattern|config|discovery|learning), scope, topic_key, content.
- consequence: asdd needs memory that is files in the repo, one binary, few tools, hygiene built in.

## ADR-002 Files are truth; SQLite is a cache (2026-12-11)
- decision: records are Markdown files with `key: value` front matter, one file per record. Epics are one file each. `.alucidmem/index/` (SQLite FTS5) is derived, gitignored, rebuildable with `alucidmem rebuild`.
- why: team merge (one file per record, collision-free ids), tool switching, `grep`-able, survives binary loss.
- cost: every Sync stats all record files (mtime+size). Measured: see DEV_LOG.

## ADR-003 Dependencies (2026-12-11)
- decision: stdlib only, plus `modernc.org/sqlite` (pure Go, no CGO, FTS5 compiled in; verified in its docs and tested).
- MCP: hand-written JSON-RPC over stdio (spec 2025-06-18 / 2025-11-25 `initialize`, `tools/list`, `tools/call`; newline-delimited, nothing but JSON on stdout). No SDK dependency. Spec 2026-07-28 moves protocol version to per-request `_meta`; server answers `tools/list` and `tools/call` without prior `initialize`, so both styles work.
- rejected: CGO sqlite (breaks single static binary), tree-sitter bindings (CGO or WASM runtime; weight not justified by P0 usage data).

## ADR-004 Code layer levels (2026-12-11)
- decision v1: level 1 only = symbol index (name, kind, signature, line range, hash, language, confidence) + anchors from records to symbols.
- level 2 (refs/callers): deferred in v0.1, built natively in v0.2 (ADR-009). Level 3 (diff impact): deferred.
- extractors: Go via `go/parser` (conf=exact); Python and GDScript via indentation scan; TypeScript, JavaScript, Rust via declaration regex + brace matching (conf=probable). Coverage is always reported; absence is never claimed without coverage.
- anchor semantics: `path#qname` binds a record to a symbol hash; `path` binds to a file hash. Hash drift => `anchor_drift` (warn) and `gc` marks the record stale. Missing symbol => `anchor_missing` (error).

## ADR-005 Active memory (2026-12-11)
- decision: one file per epic in `.alucidmem/active/`; max 4 active epics (config `max_epics`); hard cap 800 tokens per epic (`active_cap_tokens`); oldest decisions/files pruned first; `inv` line immutable once set.
- why: isolates context per epic (4 concurrent epics without mixing), survives compaction, bounded cost.

## ADR-006 Hygiene never deletes (2026-12-11)
- decision: `gc` defaults to dry-run; `--apply` archives (moves to `archive/<date>/`), never deletes. Permanent deletion only `purge-archive --apply --yes`.
- stale rule: active record older than `stale_days` (90) or anchor drift/missing => `stale`. Stale records of types feature, reference, function_rule are archived after 2x `stale_days` (180d) unverified; durable types (adr, rule, architecture, stack, guardrail, quality_profile, glossary, skill) are flagged only, never auto-archived. Logs compacted to `log_max_lines` (200); dropped head goes to archive. Epics: done/archived > 7 days, or active not updated for `active_ttl_days` (14) => archived (file moved, restorable by moving it back).

## ADR-007 Secrets (2026-12-11)
- decision: `save`, `handoff`, `import` scan text for secrets (AWS keys, private keys, JWT, bearer, GitHub/Slack/Stripe tokens, `password|token|api_key = value`, URL credentials). Default: reject. `--redact`: replace with `[REDACTED:name]`. Forbidden paths (`.env*`, `*.pem`, `id_rsa`, `.ssh/`, `.aws/`, credentials files) are rejected as anchor/source/file and skipped by the code indexer.

## ADR-008 Import granularity (2026-12-11)
- decision: `import sdd` splits constitution and ARCHITECTURE_ADR at `## ` headings into one record per section (topic `adr/adr-013`, `constitution/iii-python-code`). Logs keep the last `log_max_lines`. Bodies cap at 12,000 chars (sections 3,000).
- why: pilot run 1 (single blob per file) found ADR-013 only 1 of 2 times; chunked import raised coverage to 14/14 rubric items. Big blobs are bad retrieval units.
- state.md dialects found in the 17 real projects: `key: value` lines, one-line `key=value` pairs, Spanish `**Spec activa:**` headings. Import parses all three (tested).

## ADR-009 Native refs/callers; external bridge removed (2026-12-11, v0.2)
- decision: code layer level 2 is native. `refs(path,line,name,enclosing,kind call|ref)` lives in the same SQLite cache and is rebuilt incrementally by `code index` (a cache from an older layer is re-parsed once, tracked by `meta.code_layer`). Go uses `go/ast`; Python, GDScript, TypeScript, JavaScript, Rust use one lexical scanner (comments and strings skipped, `call` = identifier directly followed by `(`, enclosing symbol from the symbol index).
- removed in v0.2: the optional `code callers` bridge to codebase-memory-mcp (an external tool of about 300 MB that 3 of 17 surveyed projects ever mentioned). Native callers cost one table and no runtime dependency.
- honesty rules: matching is by name, never by type. Every answer ends with a coverage line (files, languages, confidence per language, "absence of results is not proof of absence unless the code is within this coverage") and reports `ambiguity=N` definitions sharing the name. Confidence: Go `exact` (syntax), others `probable`.
- evidence (see DEV_LOG): Python lexical vs `ast` on 821 real files: calls recall 100%, refs recall 99.98%; Go exact vs go/ast on this repo 100% (same parser, consistency only). TypeScript/JavaScript/Rust/GDScript unmeasured against an external parser. 16-49% of calls to project-defined names hit an ambiguous name: that, not scanner recall, is the main error source.
- cost: refs of 623 Python files = 163k rows, 41 MB cache, 0.9 s first index. Plain references skip names of 1 char and noise names (self, cls, this, nil, None, true, false, null); calls are never filtered.

## ADR-010 Epic sizing fields (2026-12-11, v0.2)
- decision: epic front matter gains `size` (trivial|normal|major), `impact` (poc|mvp|prod|client-small|client-large|strategic), `lane` (none|seq|parallel), `budget` (free text <=60 chars), `ft` (yes|no). Optional, validated on handoff, mutable (only `inv` stays immutable), shown by `status`/`epics`, emitted in `pack`, counted inside the 800-token cap. Old epic files without them load unchanged (schema_version stays 1).
- why: asdd/agrill decide lane and effort per epic; the values must survive compaction and reach every role without a separate feature record.

## ADR-011 Skill rules and comment tags (2026-12-11, v0.2)
- decision: a `skill` body needs a `CHECK:` line (`verify` error `skill_missing_check`; save does not reject, same style as guardrail). `max_skills` (default 12): save refuses a new active skill over the cap, updates of an existing topic pass; `verify` warns `skills_over_cap`. Skills join the pack of planner, implementer, review, tester after their existing types, so always-on guardrail and quality_profile keep priority.
- `code comments [PATH...]` lists comment lines whose text starts with a configurable tag (`comment_tags`, default `@sdd-,@asdd-,@human-debug`) with a token estimate per file. It measures comment overhead only; it dedupes and edits nothing.

## Pilot evidence (P7, 2026-12-11; estimates are bytes/4, not a tokenizer)
- resume load vs `pack` (budget 1,500, query by task): apgd_temp 12,673 -> 1,488 tok; tequitl-sat-documents 4,968 -> 595; code_iopendeployer 9,806 -> 996; go-sat-carta 3,797 -> 1,767 (no active epic: architect pack, not a true resume). Greenfield recovery after simulated compaction: 277 tok.
- retrieval rubric (14 tasks on 4 replicas, 4 on greenfield, rubric written before first run, ground truth from `.sdd-skill/` sources): run1 blob import mean 8.1/8.8/10/10; run2 chunked import 9.5/9.75/10/8.7 (budget overshoot and a case-insensitive noise check cost points); run3 after budget reserve and case-sensitive STALE check: 10/10 on all 18 tasks. Judge by another model: not run (limit of this eval).
- code layer accuracy vs Python `ast` (def/class): iopen 7,604 symbols recall 95.3%, end line exact 99.4%; tequitl 1,062 recall 100%, end exact 99.6%; apgd 104 recall 100%, end exact 97.1%; gosat 16 recall 100%. Extras (iopen 450) are probable false positives (defs inside strings/conditionals); output carries `conf=probable`. TypeScript/Rust extractors are unit-tested only, not measured on real corpora.
- repeatability: two consecutive pilot runs give identical scores and tokens (recency ties are broken by topic, not random id; run-to-run variance was found and fixed).
- speed: 10,000 records rebuild 0.49 s, no-op sync 33 ms, search 37 ms, pack 57 ms; code re-index of 623 files unchanged 48 ms.
- size: static binary 7.7 MB (4 platforms, CGO-free); MCP tool schemas for all 9 tools ~820 tokens (v0.2: 11 tools ~1,010).
- not done: tree-sitter/ctags spikes (decision rests on usage data and the measured accuracy above); two real users (team test merges two git branches locally); Homebrew tap (waits on private/public decision).

## Human summary (ASD-STE100 style)
The tool keeps two memories. The active memory holds the work that is open now. The context memory holds what the project needs to remember. Both are plain files in the repository. A small index makes search fast. The index can be deleted at any time. The tool never deletes memory by itself. It moves old memory to an archive folder.

```mermaid
flowchart LR
  Agent --> CLI_or_MCP
  CLI_or_MCP --> Active[active epics]
  CLI_or_MCP --> Context[context records]
  CLI_or_MCP --> Code[symbol index]
  Active --> Files[(.alucidmem files)]
  Context --> Files
  Files --> Cache[(SQLite FTS5 cache)]
  Code --> Cache
```

---

# CONTRACT v0 (frozen at P1)

schema_version=1. Breaking change => bump, `alucidmem migrate` upgrades in place; older binary refuses newer schema.

## Layout
```
.alucidmem/
  config                 key: value lines (schema_version project max_epics active_cap_tokens stale_days active_ttl_days max_guardrails log_max_lines context_cap_tokens)
  .gitignore             index/ *.db*
  active/<epic>.md       one per epic; slug [a-z0-9][a-z0-9_-]{0,40}
  context/<type>/<id>.md one per record
  archive/<yyyy-mm-dd>/  moved files, never auto-deleted
  index/index.db         derived cache (gitignored)
```

## Record file
```
---
id: <type>-<yyyymmdd>-<6hex>      (type with _ -> -)
type: rule|guardrail|adr|architecture|feature|function_rule|log|stack|reference|glossary|skill|quality_profile
topic_key: stable/topic            upsert key within type+scope
owner: <role>                      required; no owner, no save
status: active|stale|superseded|archived
scope: project|epic:<slug>|session:<id>
created: YYYY-MM-DD
last_verified: YYYY-MM-DD
source: origin (optional)
supersedes: <id> (optional; marks old record superseded)
anchor: path#qname | path (optional)
anchor_hash: 12 hex (set by tool)
tokens: N (set by tool; bytes/4)
---
body (terse, agent language)
```
Type rules: `guardrail` body must have a `CHECK:` line (verify warns otherwise), max `max_guardrails` active. `quality_profile`: at most 1 active (global per stack). `skill`: near-duplicates (Jaccard>=0.8) warned. `log`: compacted at `log_max_lines`.

## Epic file
front matter: epic status(active|done|archived) role task step next spec session updated inv; body sections `## blockers` (max 5) `## decisions` (max 10, dated) `## files` (max 20).

## CLI (agent format default, `--format human` for ASD-STE100 text + Mermaid)
init status epics timeline save get touch search pack handoff code{index,outline,find,callers} verify gc purge-archive rebuild migrate import sdd export{md,json,engram} setup mcp eval version. Exit: 0 ok, 1 error or verify errors, 2 usage.

## MCP tools (profiles: read < work < full)
read: mem_pack mem_search mem_get mem_status code_find code_outline | work: + mem_save mem_handoff | full: + mem_verify. Tool results are text; failures return `isError=true`.

## Pack by role (budget default 1500 tokens; order = active epic, always-on types, query hits, recent)
| role | allowed types (priority) | always-on |
|---|---|---|
| planner | rule guardrail glossary feature adr reference | guardrail |
| architect | architecture adr rule guardrail quality_profile feature function_rule stack skill reference | guardrail quality_profile |
| implementer | guardrail quality_profile rule function_rule feature stack | guardrail quality_profile |
| review | guardrail quality_profile rule function_rule | guardrail quality_profile |
| tester | guardrail rule feature function_rule stack | guardrail |
| sentinel | adr architecture log rule | - |
Stale records are flagged `STALE`; long records are cut with `...[+N tok: get <id>]`.

## asdd contract (who calls what)
| step | call |
|---|---|
| session start / after compaction (any role) | `mem_pack role epic query` |
| @planner after spec approval | `mem_save feature topic=spec/<id>`; `mem_handoff epic spec next=architect inv=...` |
| @architect | `mem_save` for architecture, adr, stack, skill, quality_profile, guardrail, function_rule (with anchors); `mem_handoff next=implementer` |
| @implementer | before edit `code_find`/`code_outline`; after task `mem_handoff step decisions files next=review` |
| @review | `mem_pack role=review`; checks anchors/guardrails; `mem_handoff next=tester|implementer` |
| @tester | `mem_pack role=tester`; `mem_handoff` result |
| @sentinel | `mem_pack role=sentinel`; `mem_save adr` for pivot |
| closure (@planner) | `mem_verify` must have 0 errors; `touch` or `supersede` stale records; `gc --apply`; `mem_handoff status=done` |
asdd refuses to run without `.alucidmem/` (offers `alucidmem init`).

## agrill handoff (agrill optional; asdd works without it)
agrill writes, per epic: `feature` topic=`epic/<slug>` body `goal= scope= impact=<poc|mvp|prod|client-small|client-large|strategic> budget=<tokens|rounds> open_questions=`; `glossary` topic=`term/<x>`; `adr` topic=`grill/<slug>`. asdd planner reads them with `mem_search`/`mem_pack role=planner`.

## Team model
one file per record, ids collision-free (random 6 hex), `last_verified` and `status` edits are the only common conflict surface; `.alucidmem/index/` never committed; epics are per-epic files so concurrent epics never touch the same file; same-topic concurrent upsert is last-writer-wins at git merge (resolve by hand, then `verify`).

## Hygiene policy
triggers: spec closure (asdd), on demand. `verify` read-only: invalid, secret, stale_age, anchor_drift, anchor_missing, supersedes_missing, guardrail_unverifiable, log_oversized, dup_topic, single_quality_profile, guardrail_limit, skill_near_duplicate, context_oversized, epic_limit, epic_expired. `gc` actions: archive_record, compact_log, mark_stale, archive_epic.

---

# CONTRACT v0.2 delta (additive; schema_version stays 1)

- config adds `max_skills` (12) and `comment_tags`. Epic front matter adds `size impact lane budget ft`.
- CLI: `code{index,outline,find,refs,callers,comments}`; `handoff --size --impact --lane --budget --ft`; `code callers` no longer shells out to anything.
- MCP read profile: `mem_pack mem_search mem_get mem_status code_find code_outline code_refs code_callers`; `mem_handoff` accepts `size impact lane budget ft`. 11 tools, ~1,010 schema tokens.
- verify adds `skill_missing_check` (error) and `skills_over_cap` (warn). Pack: `skill` appended to planner, implementer, review, tester types.
- refs output always ends with the COVERAGE line; `ambiguity=N` counts definitions sharing the bare name.
