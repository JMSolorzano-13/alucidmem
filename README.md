# alucidmem

Memory for AI development agents. One small Go binary. Plain files in your repository. No server, no daemon, no network.

alucidmem keeps two memories:

- **Active memory (RAM)**: what the team works on now. One file per epic: role, task, step, next action, blockers, recent decisions, touched files. Small, capped, and safe after context compaction.
- **Context memory (disk)**: what the project must remember. Rules, guardrails, ADRs, architecture, features, function rules, stack, logs, references, glossary, skills, quality profile. Every record has an owner, a verification date, and optionally an anchor to a code symbol.

An agent asks for one thing: a **pack**. A pack is a token-budgeted bundle for one role (planner, architect, implementer, review, tester, sentinel). It replaces re-reading many files at the start of a session.

```mermaid
flowchart LR
  Agent[Agent in any tool] -->|MCP stdio| Core[alucidmem]
  Agent -->|CLI| Core
  Core --> Active[Active memory: one file per epic]
  Core --> Context[Context memory: one file per record]
  Core --> Code[Symbol index with anchors]
  Active --> Files[(.alucidmem/ files in Git)]
  Context --> Files
  Files --> Cache[(SQLite FTS5 cache, gitignored)]
  Code --> Cache
```

It is the memory layer for `asdd-skill` (adaptive spec-driven development). It also works alone with any agent that can run a CLI or speak MCP.

## Contents

1. [Why files](#why-files)
2. [Install](#install)
3. [Quick start](#quick-start)
4. [Concepts](#concepts)
5. [Command reference](#command-reference)
6. [Pack: the context bundle](#pack-the-context-bundle)
7. [Code layer](#code-layer)
8. [Hygiene: verify and gc](#hygiene-verify-and-gc)
9. [MCP server and tool setup](#mcp-server-and-tool-setup)
10. [Use with asdd-skill and agrill-skill](#use-with-asdd-skill-and-agrill-skill)
11. [Import and export](#import-and-export)
12. [Team use with Git](#team-use-with-git)
13. [Security](#security)
14. [Configuration](#configuration)
15. [Measured results](#measured-results)
16. [Troubleshooting](#troubleshooting)
17. [Development](#development)
18. [Limits and roadmap](#limits-and-roadmap)
19. [License](#license)

## Why files

- The **files are the truth**. Records are Markdown with a small header. You can read, diff, review, and merge them with Git.
- The **index is a cache**. SQLite with FTS5 lives in `.alucidmem/index/` and is ignored by Git. Delete it any time. `alucidmem rebuild` makes it again.
- **One file per record** and **one file per epic**. Two people rarely touch the same file, so merges are clean.
- **Nothing is deleted by accident.** `gc` shows a plan first. Applying it moves files to `archive/`.
- **Few tools, short descriptions.** The MCP server has 11 tools (about 1,010 tokens of schemas for all of them).

## Install

### Requirements

- Go 1.26 or newer to build. If your Go is 1.21 or newer, it downloads the right toolchain by itself (the `go.mod` asks for 1.26).
- Git (only for team use and the Git tests).
- No C compiler. The SQLite driver is pure Go (`CGO_ENABLED=0` works).

### Option 1: build from source

```bash
git clone https://github.com/JMSolorzano-13/alucidmem.git
cd alucidmem
make build                      # writes bin/alucidmem
sudo install -m 0755 bin/alucidmem /usr/local/bin/alucidmem   # or any directory in PATH
alucidmem version
```

### Option 2: `go install`

```bash
go install github.com/JMSolorzano-13/alucidmem/cmd/alucidmem@latest
```

The binary goes to `$(go env GOBIN)`, or to `$(go env GOPATH)/bin` when `GOBIN` is empty. Put that directory in your `PATH`.

If the repository is private, tell Go to skip the public proxy for it:

```bash
export GOPRIVATE=github.com/JMSolorzano-13/*
```

### Option 3: static binaries for other machines

```bash
make dist        # dist/alucidmem-{darwin,linux}-{arm64,amd64} + checksums.txt
```

Copy the file for the target machine, check the hash with `shasum -a 256 -c checksums.txt`, make it executable, and put it in `PATH`. Each binary is about 8 MB and has no runtime dependency. GitHub Releases are not published yet.

### Check the install

```bash
alucidmem version      # alucidmem 0.2.0
alucidmem help
```

### Update and uninstall

- Update: build or install again. Then run `alucidmem migrate` inside each project. A binary refuses a memory folder from a newer schema and tells you to upgrade.
- Uninstall: remove the binary. Your memory stays in `.alucidmem/` as plain files. To remove it from a project, delete that folder.

## Quick start

Five minutes, from an empty project.

```bash
cd my-project
alucidmem init --project my-project
```

This creates `.alucidmem/` with its own `.gitignore` for the cache.

**1. The architect saves durable knowledge.**

```bash
alucidmem save --type adr --topic adr/storage --owner architect \
  --body "ADR-001 storage: sqlite via modernc. Single binary, local-first."

alucidmem save --type quality_profile --topic quality/go --owner architect \
  --body "stack=go: stdlib first; errors explicit; no floats for money; table tests"

alucidmem save --type guardrail --topic guard/money --owner architect --body $'DENY: float types in money code\nCHECK: ! grep -rE "float(32|64)" internal/billing'

# a rule tied to code: the anchor stores the symbol hash
alucidmem save --type function_rule --topic rule/total --owner architect \
  --anchor 'internal/billing/invoice.go#Total' \
  --body "Total uses integer cents only; check overflow before add"
```

**2. Roles hand off the active work.**

```bash
alucidmem handoff --epic invoices --role architect --task "Design invoice totals" --next implementer \
  --inv "gates never skipped | fix-forward | constitution=law"

alucidmem handoff --epic invoices --role implementer --task "Task 2 round totals" --step "writing tests" \
  --next review --decision "int64 cents, half-even rounding" --file internal/billing/invoice.go
```

**3. A new session, or after compaction: ask for a pack.**

```bash
alucidmem pack --role implementer --epic invoices --query "invoice total rounding" --budget 1200
```

Output (agent format, short):

```
PACK role=implementer project=my-project budget=1200
EPIC invoices status=active role=implementer spec= updated=2026-12-11
  inv: gates never skipped | fix-forward | constitution=law
  task: Task 2 round totals
  next: review
  decision: 2026-12-11 int64 cents, half-even rounding
[guardrail-... guard/money v=2026-12-11] guardrail
DENY: float types in money code
...
END used=277 budget=1200 dropped=0 items=4
```

**4. Check health and clean up.**

```bash
alucidmem verify            # read-only. Exit 1 when it finds errors.
alucidmem gc                # shows the plan. Changes nothing.
alucidmem gc --apply        # archives. Never deletes.
alucidmem --help
```

Add `--format human` to most commands for short plain sentences and Mermaid diagrams:

```bash
alucidmem status --format human
```

## Concepts

### Folder layout

```
.alucidmem/
  config                    key: value limits (see Configuration)
  .gitignore                ignores index/ and *.db*
  active/<epic>.md          one file per epic
  context/<type>/<id>.md    one file per record
  archive/<yyyy-mm-dd>/     moved files; never auto-deleted
  index/index.db            derived cache (not committed)
```

alucidmem finds `.alucidmem/` by walking up from the current directory. You can force it with `--dir PATH` (the project directory) or `ALUCIDMEM_DIR=/path/to/.alucidmem`.

### Record

```
---
id: rule-20261211-a3f9c2
type: rule
topic_key: auth/jwt
owner: architect
status: active
scope: project
created: 2026-12-11
last_verified: 2026-12-11
anchor: src/auth.py#Auth.login
anchor_hash: 75f6f49d9d4c
tokens: 13
---
JWT expiry is enforced on every protected endpoint.
```

- `id` is `<type>-<yyyymmdd>-<6 hex>`. It never collides between two people.
- `topic_key` is the stable name. Saving again with the same `type`, `topic_key` and `scope` **updates** that record.
- `owner` is required. No owner, no save.
- `status`: `active`, `stale`, `superseded`, `archived`.
- `scope`: `project`, `epic:<slug>`, or `session:<id>`.
- `supersedes: <id>` marks the old record as superseded.
- `anchor` binds the record to code (`path#Symbol` or just `path`). `anchor_hash` is set by the tool.

### Record types

| Type | Use it for | Extra rule |
|---|---|---|
| `rule` | Constitution, conventions, standards | |
| `guardrail` | Hard limits agents must not cross | Needs a `CHECK:` line. Max 40 active (configurable). |
| `adr` | Architecture decisions | |
| `architecture` | Structure, modules, flows | |
| `feature` | Feature map, specs, epics | |
| `function_rule` | Rules tied to a function or class | Use an anchor. |
| `log` | Dev log, decisions log, tech debt | Compacted at 200 lines. |
| `stack` | Technology and versions | |
| `reference` | External sources, with date | |
| `glossary` | Terms | |
| `skill` | Skills of the project, kept by the architect | Needs a `CHECK:` line (`verify` error otherwise). Max 12 active (`max_skills`). Near-duplicates are reported. |
| `quality_profile` | One global quality profile for the stack | At most 1 active. |

### Epic (active memory)

One file per epic in `.alucidmem/active/`. The slug is `a-z 0-9 _ -`, up to 41 characters.

- Fields: `status` (`active`, `done`, `archived`), `role`, `task`, `step`, `next`, `spec`, `session`, `updated`, `inv`, plus the sizing fields below.
- Sizing fields (all optional, all mutable, saved in the epic header, shown by `status` and `epics`, included in `pack`, and counted in the 800-token cap):
  - `size`: `trivial`, `normal`, `major`
  - `impact`: `poc`, `mvp`, `prod`, `client-small`, `client-large`, `strategic`
  - `lane`: `none`, `seq`, `parallel`
  - `budget`: free text, up to 60 characters, for example `tokens=200k rounds=3`
  - `ft`: `yes` or `no`
  - Bad values are refused. `inv` rules do not change.
- Sections: blockers (max 5), decisions (max 10, dated), files (max 20).
- `inv` is the **invariants line**. After it is set, it cannot change unless you pass `--force-inv`.
- Hard cap of 800 tokens per epic. When a hand-off goes over, the oldest decisions and files are pruned first, and the command tells you what it pruned.
- At most **4 active epics** at the same time. Close one (`--status done`) to open another.

## Command reference

Every command accepts `--format agent|human` (default `agent`) and `--dir PATH`. Flags can come before or after positional arguments. Exit codes: `0` ok, `1` error or `verify` errors, `2` usage.

### Setup and status

| Command | What it does |
|---|---|
| `init [--project NAME]` | Create `.alucidmem/`. Safe to run twice. |
| `status` | Counts by type and status, epics, indexed code languages. |
| `epics` | List epics. |
| `timeline [--limit N]` | Latest records and epic updates. |
| `version` | Print the version. |

### Records

| Command | What it does |
|---|---|
| `save --type T --topic K --owner R [--scope S] [--anchor path#sym] [--supersedes ID] [--source X] [--status S] [--redact] [--body TEXT]` | Create or update a record. The body comes from `--body` or from stdin. Max 64 KB. |
| `get KEY` | Show one record by id or `topic_key`. Shows `anchor_state` (`ok`, `drift`, `missing`). |
| `touch KEY` | Re-verify: new date, new anchor hash, status back to `active`. |
| `search WORDS... [--type T]... [--limit N]` | Ranked full-text search. Superseded and archived records are excluded. |
| `pack --role R [--epic E] [--query Q] [--budget N]` | Build the context bundle. Default budget 1500 tokens, max 20000. |

### Active memory

```bash
alucidmem handoff --epic E \
  [--status active|done|archived] [--role R] [--task T] [--step S] [--next N] \
  [--spec ID] [--session ID] [--inv LINE] [--force-inv] \
  [--size trivial|normal|major] [--impact poc|mvp|prod|client-small|client-large|strategic] \
  [--lane none|seq|parallel] [--budget TEXT] [--ft yes|no] \
  [--decision D]... [--blocker B]... [--file F]... [--clear-blockers]
```

Only the fields you pass are changed. Decisions and files are appended.

### Code layer

The code layer gives agents the shape of the code without reading whole files. It has two levels.

- **Level 1, symbol index**: definitions with line ranges and hashes. It also gives records an **anchor**.
- **Level 2, references and callers**: where a name is used, and which symbol contains each use. It lives in the same SQLite cache, in a `refs` table, and `code index` keeps it fresh.

| Language | Symbols | References and callers | Confidence |
|---|---|---|---|
| Go | `go/parser` | `go/ast`: call targets, selector names, identifiers | `exact` |
| Python | indentation scan | lexical scan (comments and strings skipped, f-string expressions scanned) | `probable` |
| GDScript | indentation scan | lexical scan | `probable` |
| TypeScript, JavaScript | declaration patterns and brace matching | lexical scan (template strings and regex literals handled) | `probable` |
| Rust | declaration patterns and brace matching | lexical scan (raw strings, lifetimes and macros handled) | `probable` |

For each symbol: path, qualified name, kind, signature, line range, a 12-character content hash, language, confidence.
For each reference: path, line, name, enclosing qualified symbol, and kind: `call` when the identifier is directly followed by `(` (or is a Go call target, or a Rust `name!(` macro), `ref` for any other use.

```bash
alucidmem code index
alucidmem code outline internal/billing/invoice.go
alucidmem code find Auth.login
alucidmem code find '/^Invoice.*Total$/'
alucidmem code callers Total            # call sites of Total
alucidmem code refs Invoice.Total       # same name match, all uses, not only calls
alucidmem code comments --tag @sdd-     # comment overhead of header tags
```

`code refs` output (agent format):

```
REFS name=Total n=3 files=2 ambiguity=2
  def internal/billing/invoice.go#Invoice.Total L40
  def internal/billing/cart.go#Cart.Total L12
internal/billing/invoice.go
  L88 in Invoice.Round call
internal/report/monthly.go
  L21 in Monthly call
  L30 in Monthly ref
COVERAGE files=14 langs=[go=14] confidence=[go:exact] | name match, no type resolution; absence of results is not proof of absence unless the code is within this coverage
```

Rules:

- **Name match, no types.** `NAME` can be `Qualified.name` or a bare name. Only the last segment is matched. `ambiguity` is the number of indexed definitions that share it, so the agent knows when a result may mix unrelated functions. When it is greater than 1, up to 5 definitions are listed.
- **Every answer ends with a coverage line**: files indexed, languages, confidence per language. Absence of results is not proof of absence. Dynamic calls, reflection, generated code, and files outside the coverage are not seen.
- **What counts as a reference**: every identifier except keywords and the definition name itself (function, class, type, package, import alias). Parameter names, assignment targets, and field names are references. Names of one character, `self`, `cls`, `this`, `nil`, `None`, `true`, `false`, `null` and similar are not stored as plain references (calls are always stored).
- `code comments` lists comment lines that start with a header tag after a comment marker. The tags come from `--tag` (repeatable) or the `comment_tags` config key (default `@sdd-`, `@asdd-`, `@human-debug`). It reports lines and an estimated token cost per file, so a skill can see how much comment overhead exists. It does not remove or merge anything.
- The index skips `.git`, `node_modules`, `vendor`, `venv`, `__pycache__`, `dist`, `build`, `target`, all dot-folders, files over 1 MB, and credential files. Without coverage, do not claim a symbol does not exist.
- Re-indexing is incremental (path, size, modification time). 623 unchanged files take about 20 ms. A cache made by an older version is re-parsed once to fill the references table.
- The references table costs space: about 160,000 rows and a 41 MB cache for a 623-file Python project (it is a cache; delete it any time).
- **Anchors**: `--anchor path#Symbol` stores the symbol hash. `verify` compares it again later.
  - same hash: `ok`
  - changed hash: `anchor_drift` (warning). `gc --apply` marks the record `stale`.
  - symbol gone: `anchor_missing` (error)
  - After you review the record against the new code, run `alucidmem touch KEY`.
- A save with an anchor that does not resolve is refused.
- Level 3 (change impact from a Git diff) is not built. See [Limits and roadmap](#limits-and-roadmap).

## Hygiene: verify and gc

### `verify` (read-only)

| Code | Severity | Meaning |
|---|---|---|
| `invalid` | error | A record header is not valid. |
| `secret` | error | A secret pattern is in a record body. |
| `anchor_missing` | error | The anchored symbol does not exist. |
| `skill_missing_check` | error | A skill has no `CHECK:` line. |
| `dup_topic` | error | Two live records share type, topic and scope. |
| `single_quality_profile` | error | More than one active quality profile. |
| `guardrail_limit` | error | More active guardrails than `max_guardrails`. |
| `epic_limit` | error | More active epics than `max_epics`. |
| `stale_age` | warn | Not verified for more than `stale_days`. |
| `anchor_drift` | warn | The code under the anchor changed. |
| `supersedes_missing` | warn | `supersedes` points to an unknown id. |
| `guardrail_unverifiable` | warn | A guardrail has no `CHECK:` line. |
| `log_oversized` | warn | A log has more than `log_max_lines` lines. |
| `skill_near_duplicate` | warn | Two skills are very similar. |
| `skills_over_cap` | warn | More active skills than `max_skills`. |
| `context_oversized` | warn | Live context is over `context_cap_tokens`. |
| `epic_expired` | warn | An active epic was not updated for `active_ttl_days`. |

### `gc` (dry run by default)

| Action | When |
|---|---|
| `mark_stale` | Active record older than `stale_days`, or its anchor drifted or is missing. |
| `archive_record` | Record is `superseded` or `archived`. Also: stale for more than twice `stale_days`, for the types `feature`, `reference`, `function_rule`. |
| `compact_log` | Log has more than `log_max_lines` lines. The oldest lines go to `archive/`. |
| `archive_epic` | Epic is `done` or `archived` for more than 7 days, or active but not updated for `active_ttl_days`. |

- `gc --apply` **moves** files to `archive/<date>/`. Move a file back to restore it.
- Durable types (`adr`, `rule`, `architecture`, `stack`, `guardrail`, `quality_profile`, `glossary`, `skill`) are flagged but never archived by `gc`.
- Permanent deletion exists only as `purge-archive --days N --apply --yes`.
- Run `verify` and `gc --apply` at the end of every spec.

## MCP server and tool setup

`alucidmem mcp` speaks Model Context Protocol over stdio. It accepts the protocol versions 2024-11-05, 2025-03-26, 2025-06-18 and 2025-11-25. It also answers `tools/list` and `tools/call` without a prior `initialize`.

### Profiles

| Profile | Tools |
|---|---|
| `read` | `mem_pack`, `mem_search`, `mem_get`, `mem_status`, `code_find`, `code_outline`, `code_refs`, `code_callers` |
| `work` | `read` plus `mem_save`, `mem_handoff` |
| `full` | `work` plus `mem_verify` |

Give `read` to review and test roles. Give `work` to roles that write. Tool failures return `isError: true` with a message the agent can act on.

### Configure a tool

```bash
alucidmem setup claude-code            # prints the JSON. Writes nothing.
alucidmem setup claude-code --apply    # merges into ./.mcp.json. Keeps a .bak-<time> copy.
alucidmem setup cursor --apply         # ./.cursor/mcp.json
alucidmem setup grok                   # Grok Build reads Claude/Cursor MCP files; check with its MCP view
alucidmem setup antigravity            # path not verified against Antigravity docs: check it
alucidmem setup opencode               # print-only; verify the schema in OpenCode docs
alucidmem setup instructions           # the agent protocol to paste in AGENTS.md / CLAUDE.md
```

`--apply` only edits project-level files, merges with what is there, and refuses to touch a file that is not valid JSON. The generated command is the absolute path of the binary you ran.

If the client does not start the server inside your project folder, add the project to the arguments (`"args": ["mcp", "--profile", "work", "--dir", "/path/to/project"]`) or set `ALUCIDMEM_DIR=/path/to/project/.alucidmem` in the server environment.

### Agent protocol (what to tell your agents)

`alucidmem setup instructions` prints this text:

1. Start of session or after compaction: `mem_pack role=<role> epic=<slug> query=<task keywords>`.
2. Before changing code: `code_find` and `code_outline`. To see what a change touches: `code_callers NAME` or `code_refs NAME`, and read the coverage line. Look at `STALE` and `anchor_state`.
3. At every role hand-off: `mem_handoff epic role task step next [decisions files]`. When planning, also set `size`, `impact`, `lane`, `budget`, `ft`.
4. Durable knowledge only: `mem_save type topic body owner [anchor=path#symbol]`. Reuse the topic to update. Guardrails and skills need a `CHECK:` line.
5. Never store secrets, raw logs or chat. Add a code comment only when memory does not already hold it.
6. End of spec: `mem_verify`. Fix errors. Re-verify stale records with `touch`, or supersede them.

## Use with asdd-skill and agrill-skill

`asdd-skill` requires alucidmem. If `.alucidmem/` is missing, it stops and offers `alucidmem init`. `agrill-skill` does not need alucidmem. It can hand its result over.

| Step in asdd | Call |
|---|---|
| Session start or after compaction (any role) | `mem_pack role epic query` |
| Planner, after spec approval | `mem_save feature topic=spec/<id>`, then `mem_handoff epic spec next=architect inv=... size impact lane budget ft` (epic sizing fields) |
| Architect | `mem_save` for architecture, adr, stack, skill (with a `CHECK:` line, max 12), quality_profile, guardrail, function_rule (with anchors), then `mem_handoff next=implementer` |
| Implementer | `code_find` / `code_outline` before editing, `code_callers` / `code_refs` to see what a change reaches (read the coverage line). After each task: `mem_handoff step decisions files next=review` |
| Review | `mem_pack role=review`. Check guardrails, anchors, callers of changed symbols. `mem_handoff next=tester` or `implementer` |
| Tester | `mem_pack role=tester`, then `mem_handoff` with the result |
| Sentinel | `mem_pack role=sentinel`. `mem_save adr` for the pivot |
| Closure (planner) | `mem_verify` has 0 errors. `touch` or supersede stale records. `gc --apply`. `mem_handoff status=done` |

Handoff from agrill (per epic):

- `feature`, topic `epic/<slug>`, body `goal= scope= impact=<poc|mvp|prod|client-small|client-large|strategic> budget=<tokens|rounds> open_questions=`
- The planner copies `size`, `impact`, `lane`, `budget`, `ft` into the epic with `mem_handoff`, so every role sees them in `mem_pack`.
- `glossary`, topic `term/<x>`
- `adr`, topic `grill/<slug>`

The planner reads them with `mem_search` or `mem_pack role=planner`.

Why this fits the 4-epic rule: each epic has its own active file. A subagent or fresh context for an epic starts with `mem_pack role=<role> epic=<slug>` and does not need the chat history of the other epics.

## Import and export

### Import an existing `.sdd-skill/`

```bash
alucidmem import sdd path/to/.sdd-skill            # plan only
alucidmem import sdd path/to/.sdd-skill --apply    # write records and the epic
```

- `context_ai.md` becomes the `architecture` record `arch/overview`.
- `docs/constitution.md` and `baseline/ARCHITECTURE_ADR.md` are split at `## ` headings: one record per section (for example `adr/adr-013`, `constitution/iii-python-code`).
- `baseline/TECH_STACK.md` becomes the `stack` record `stack/main`. `docs/agents.md` becomes `reference`. ADR ids name sections only in the ADR file; constitution sections are named by their heading.
- `baseline/TECH_DEBT.md`, `baseline/DEV_LOG.md`, `history/decisions.log` become `log` records (last 200 lines).
- Each `specs/*/spec.md` becomes a `feature` record `spec/<id>` (first 60 lines); a spec folder with only `bug.md` becomes `bug/<id>`.
- `state.md` becomes one epic. The three state dialects found in real projects are read: `key: value`, one-line `key=value`, and Spanish `**Spec activa:**` headings.
- Secrets are redacted. The source folder is never changed.
- A record that already exists under the same topic and was not imported from `.sdd-skill/` (for example one an agent wrote) is kept, and the plan says so.
- The plan reports what it did not import (`skipped`, grouped: `prompts/*`, `human/*`, `specs/*/plan.md`, ...), what it truncated or tailed in each record's note, and `hint` lines for `.gamedev/` or `.grill/` next to the source, which this command does not read. The first line says whether it was a dry run.

### Export

```bash
alucidmem export --to md > MEMORY.md       # human-readable document
alucidmem export --to json > memory.json
alucidmem export --to engram > engram.jsonl
```

The `engram` format is one JSON object per line with `title`, `type`, `scope`, `topic_key`, `content`. These are the arguments of Engram's `mem_save`, taken from its documentation. The file is not tested against a running Engram.

## Team use with Git

- **Commit** `.alucidmem/` (it has its own `.gitignore`). Do not commit `index/`.
- Records and epics are one file each. Two people adding different records, or working different epics, merge without conflicts (tested with two branches).
- The one known conflict: two people edit the **same record** on two branches. Git shows a normal conflict on that file. Fix it, then run `alucidmem verify`.
- After `git pull`, nothing special is needed. The cache syncs itself on the next command. If something looks wrong, run `alucidmem rebuild`.
- A typical review habit: look at the diff of `.alucidmem/` in each pull request, like code.

## Security

- `save`, `handoff` and `import` scan for secrets: AWS keys, private keys, JWTs, bearer tokens, GitHub, Slack and Stripe tokens, `password|secret|token|api_key = value`, and credentials in URLs.
  - Default: the command is **refused**.
  - With `--redact` (and always on import): the secret becomes `[REDACTED:<kind>]`.
- These paths are refused as anchor, source or file, and skipped by the code indexer: `.env`, `.env.*`, `.npmrc`, `.pypirc`, `.netrc`, `*.pem`, `*.key`, `*.p12`, `*.pfx`, `id_rsa`, `id_ed25519`, `credentials`, `credentials.json`, anything under `.ssh/`, `.aws/`, `.gnupg/`, `.kube/`.
- Limits: a record body is at most 64 KB. `search` returns at most 100 hits. `pack` budget is at most 20,000 tokens. MCP messages are read up to 8 MB.
- The MCP server reads and writes only inside `.alucidmem/` (and reads source files to build the symbol index). It opens no port and makes no network call.
- The scanner is pattern-based. It is a safety net, not a guarantee. Do not paste secrets into memory.

## Configuration

`.alucidmem/config` is a plain `key: value` file. Edit it with any editor.

| Key | Default | Meaning |
|---|---|---|
| `schema_version` | 1 | On-disk format. Changed only by `migrate`. |
| `project` | folder name | Name shown in packs. |
| `max_epics` | 4 | Active epics at the same time. |
| `active_cap_tokens` | 800 | Size cap of one epic file. |
| `stale_days` | 90 | Age at which an active record becomes stale. |
| `active_ttl_days` | 14 | Days without update before an active epic is archived. |
| `max_guardrails` | 40 | Active guardrails allowed. |
| `max_skills` | 12 | Active skills allowed. A new skill over the cap is refused. Updating an existing topic is allowed. |
| `log_max_lines` | 200 | Lines kept in a `log` record. |
| `context_cap_tokens` | 60000 | Soft cap for all live records (`verify` warns). |
| `comment_tags` | `@sdd-,@asdd-,@human-debug` | Header-tag prefixes for `code comments`. |

Environment: `ALUCIDMEM_DIR` points to a `.alucidmem` folder directly.

## Measured results

Numbers come from this repository's tests and pilots on 2026-12-11. Items marked v0.2 were added in that version. Tokens are estimates (bytes / 4).

- **Resume cost** on replicas of real projects (old `.sdd-skill/` load, then `pack` with budget 1500 and a task query): 12,673 to 1,488 (apgd_temp), 9,806 to 996 (code_iopendeployer), 4,968 to 595 (tequitl-sat-documents). For go-sat-carta (no active epic) 3,797 to 1,767, which is not a like-for-like resume. A new project after a simulated compaction: 277.
- **Retrieval rubric**: 18 tasks, rubric written before the first run, ground truth taken from the original files. Final result 18/18 at 10/10. Earlier runs scored lower and found real problems (large blobs, budget overshoot, random ordering), all fixed. No second-model judge was used.
- **Code layer accuracy** against Python's `ast` on 4 real projects: recall 95.3% to 100%, end line exact 97.1% to 99.6%. TypeScript and Rust extractors have unit tests but were not measured on real code.
- **Callers and refs accuracy (v0.2)**, scored on (file, line, name) sets by `go test ./internal/code -run Accuracy -v`:
  - Go, exact path vs an independent `go/ast` pass over this repository: calls 2,715 of 2,715 (precision 100%, recall 100%), all references 12,406 of 12,406, enclosing symbol of calls correct 2,675 of 2,675. This is the same parser on both sides, so it checks the storage and the enclosing logic, not the parser. It does not measure name ambiguity (see below).
  - Python, lexical scanner vs Python's `ast` (Name, Attribute, argument, keyword, import and `global` names count as occurrences; definition names do not). Fixture: calls 24/24, refs 83/83. Real code, 821 files from 3 projects: calls precision 100%, recall 100% (iopen 28,882 of 28,883, tequitl 5,792 of 5,792, apgd 492 of 492); references precision 100%, recall 99.98% to 100% (iopen 158,785 of 158,811, tequitl 24,779 of 24,779, apgd 2,522 of 2,522). The `ast` truth was adjusted twice while building the test (import module names, keyword lines): the first run showed 96% reference precision. Those were gaps in the truth set, not in the scanner, but the numbers above are after that tuning.
  - Lexical scanner run on Go source vs `go/ast` (a proxy for the TypeScript, JavaScript and Rust scanners, which share its code): calls precision 98.7%, recall 100%; references precision 99.8%, recall 99.5%.
  - **Not measured**: TypeScript, JavaScript, Rust and GDScript against an external parser (no ground-truth tool was used). They share the lexical scanner and have unit tests only, so they stay at `probable` and their numbers are not claimed. Known misses: TypeScript generic calls such as `f<T>(x)`, calls with a space before `(`.
  - **Name ambiguity is the real limit, not scanner recall.** Of the calls whose name is also defined in the project, 27% in this repository, 18% in tequitl-sat-documents, 16% in apgd_temp and 49% in the iopen replica (it contains a vendored virtualenv) target a name with more than one definition. A name match can mix unrelated functions there. The `ambiguity=N` field and the listed definitions show it on each answer.
- **Cost of the reference table (v0.2)**: iopen replica, 623 files: first index 0.9 s, 30,203 calls and 163,355 references, 41 MB cache; unchanged re-index 22 ms.
- **Speed**, 10,000 records: rebuild 0.49 s, no-op sync 33 ms, search 37 ms, pack 57 ms.
- **Bounded growth**: over 120 simulated specs the live context stops growing after the stale window and peaks at about half of the unbounded size.
- **Size**: static binary of about 8 MB. The MCP tool schemas for all 11 tools are about 1,010 tokens (they were about 820 for 9 tools in v0.1: two read tools and five handoff fields added about 190).

Reproduce:

```bash
make build
go test ./internal/code -run Accuracy -v   # prints the precision and recall lines
ALUCIDMEM_TEST_PYDIR=/path/to/python/project go test ./internal/code -run AccuracyPythonCorpus -v
bash scripts/pilot.sh        # replicates 4 real projects under /tmp/am-pilot (originals untouched)
bash scripts/greenfield.sh   # new project flow, compaction recovery, anchor drift
```

`pilot.sh` expects the projects under `~/SWE`. Edit the paths in the script for your machine.

## Troubleshooting

| Symptom | Fix |
|---|---|
| `no .alucidmem found` | Run `alucidmem init`, run from inside the project, or pass `--dir`. |
| `schema N is newer than this binary` | Update alucidmem. |
| `secret detected` | Remove the secret, or use `--redact`. |
| `anchor ... not found in code index` | Check the path and symbol with `alucidmem code find NAME`. Check the language is supported. |
| `N active epics already` | Close one: `handoff --epic E --status done`. |
| `epic exceeds cap` | Shorten `task`, `next` or `inv`. |
| Search or pack looks stale or wrong | `alucidmem rebuild`. |
| `verify` reports `dup_topic` | Two records share a topic. Keep one, `supersede` or archive the other. |
| MCP client shows no tools | Run `alucidmem mcp` by hand and paste `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`. Check the client starts it in the project folder (or pass `--dir`). Stdout carries JSON only; logs go to stderr. |
| `code callers` shows nothing | Read the `COVERAGE` line. The file or language may not be indexed, the call may be dynamic, or the name may differ. Absence of results is not proof of absence. |

## Development

```bash
make test     # go test ./...
make vet      # go vet + gofmt check
make build    # bin/alucidmem
make dist     # static binaries for 4 platforms
make pilot    # build + scripts/pilot.sh
```

Project layout:

```
cmd/alucidmem/        entry point
internal/rec/         record model and file format
internal/store/       files: records, epics, config, archive
internal/index/       SQLite FTS5 cache
internal/code/        symbol and reference extractors, anchors, comment tags
internal/pack/        role bundles
internal/hygiene/     verify, gc, purge
internal/adapt/       import sdd and exports
internal/app/         service layer shared by CLI and MCP
internal/mcp/         MCP stdio server
internal/cli/         commands, setup, eval
evals/                fixed rubrics for the pilots
scripts/              pilot.sh, greenfield.sh
```

Design decisions and the frozen contract (schema v1) are in `ARCHITECTURE_ADR.md`. Stack and commands are in `TECH_STACK.md`. The change history is in `DEV_LOG.md`.

Tests cover: record format, upsert and supersede, secret handling, epic limits and caps, concurrent saves, extractors for 5 languages, references and callers (precision and recall against `go/ast` and Python `ast`), anchors and drift, epic sizing fields, skill rules, hygiene over 120 simulated specs, two Git branches merging, 10,000-record performance, MCP protocol and profiles, a state shared between an MCP session and the CLI, and `setup` merging with backups.

## Limits and roadmap

- **Code layer level 3** (change impact from a Git diff) is not built.
- **References are name matches.** No type resolution, not even for Go. Two unrelated functions with the same name are not told apart (`ambiguity` shows it). Dynamic calls, reflection and generated code are invisible.
- **Probable extractors**: Python, GDScript, TypeScript, JavaScript and Rust use light parsing. They can miss or invent a symbol in odd code (definitions inside strings or conditionals). Results show `conf=probable`. The reference scanner is measured only for Python (against `ast`); for TypeScript, JavaScript, Rust and GDScript there is no external ground truth yet, so treat their callers and refs as unmeasured.
- **Engram export** follows Engram's documented `mem_save` arguments but is untested against a running Engram.
- **Tool setup** for OpenCode, Grok Build and Antigravity is print-only or based on documentation of other tools. Verify against each tool's docs.
- **Not yet**: GitHub Releases and a Homebrew tap, a second-model judge for the evals, a test with two real users.
- Token numbers are estimates, not tokenizer counts.

## License

MIT. See [LICENSE](LICENSE).
