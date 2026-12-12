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
  Code -. optional .-> CBM[codebase-memory-mcp]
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
11. [Import, export, bridges](#import-export-bridges)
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
- **Few tools, short descriptions.** The MCP server has 9 tools (about 820 tokens of schemas for all of them).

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
alucidmem version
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
| `skill` | Skills of the project, kept by the architect | Near-duplicates are reported. |
| `quality_profile` | One global quality profile for the stack | At most 1 active. |

### Epic (active memory)

One file per epic in `.alucidmem/active/`. The slug is `a-z 0-9 _ -`, up to 41 characters.

- Fields: `status` (`active`, `done`, `archived`), `role`, `task`, `step`, `next`, `spec`, `session`, `updated`, `inv`.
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
  [--decision D]... [--blocker B]... [--file F]... [--clear-blockers]
```

Only the fields you pass are changed. Decisions and files are appended.

### Code layer

| Command | What it does |
|---|---|
| `code index` | Refresh the symbol index (incremental). Prints coverage. |
| `code outline PATH` | Symbols of one file, in source order. |
| `code find PATTERN` | Find symbols by name. Use `/regex/` for a regular expression. |
| `code callers NAME` | Callers of a function through the optional codebase-memory-mcp bridge. |

### Hygiene

| Command | What it does |
|---|---|
| `verify` | Read-only health check. Exit 1 when it finds errors. |
| `gc [--apply]` | Plan (default) or apply the cleanup. |
| `purge-archive --days N [--apply --yes]` | Delete archive day-folders older than N days. Needs both flags. |
| `rebuild` | Drop and rebuild the derived cache. |
| `migrate` | Upgrade the on-disk schema in place. |

### Integration

| Command | What it does |
|---|---|
| `import sdd PATH [--apply]` | Import a `.sdd-skill/` folder. Dry run by default. |
| `export --to md\|json\|engram` | Write the memory to stdout in another format. |
| `setup TOOL [--apply] [--profile P] [--dir D]` | Print or write the MCP config for a tool. `TOOL`: `claude-code`, `cursor`, `grok`, `antigravity`, `opencode`, `instructions`. |
| `mcp [--profile read\|work\|full]` | Run the MCP server on stdio. |
| `eval run FILE.json [--dir D]` | Score `pack` output against a fixed rubric. |

## Pack: the context bundle

`pack` fills the budget in this order, and stops when the budget is full:

1. **Active epics** (or only `--epic E`): invariants, task, step, next, blockers, decisions, files.
2. **Always-on types** for the role (guardrails, quality profile).
3. **Query matches** (`--query`), ranked, limited to the types the role may see.
4. **Recent records** of the role's types. This share is small (25% of what is left) when a query is given, and larger (60%) when it is not.

| Role | Types it may receive (in priority order) | Always on |
|---|---|---|
| `planner` | rule, guardrail, glossary, feature, adr, reference | guardrail |
| `architect` | architecture, adr, rule, guardrail, quality_profile, feature, function_rule, stack, skill, reference | guardrail, quality_profile |
| `implementer` | guardrail, quality_profile, rule, function_rule, feature, stack | guardrail, quality_profile |
| `review` | guardrail, quality_profile, rule, function_rule | guardrail, quality_profile |
| `tester` | guardrail, rule, feature, function_rule, stack | guardrail |
| `sentinel` | adr, architecture, log, rule | none |

- `STALE` marks a record whose date is old or whose anchored code changed.
- A long record is cut and ends with `...[+N tok: get <id>]`. Use `get <id>` for the full text.
- The last line is `END used=… budget=… dropped=… items=…`. `dropped` counts records that did not fit.
- Token counts are estimates: bytes divided by 4.
- A scope `epic:<slug>` record shows only when you pass that epic.
- The ordering is deterministic. The same memory gives the same pack.

## Code layer

Level 1 of the code layer is a **symbol index**. It gives agents the shape of the code without reading whole files. It also gives records an **anchor**.

| Language | Extractor | Confidence |
|---|---|---|
| Go | `go/parser` from the standard library | `exact` |
| Python | indentation scan | `probable` |
| GDScript | indentation scan | `probable` |
| TypeScript, JavaScript | declaration patterns and brace matching | `probable` |
| Rust | declaration patterns and brace matching | `probable` |

For each symbol: path, qualified name, kind, signature, line range, a 12-character content hash, language, confidence.

```bash
alucidmem code index
alucidmem code outline internal/billing/invoice.go
alucidmem code find Auth.login
alucidmem code find '/^Invoice.*Total$/'
```

Rules:

- The index skips `.git`, `node_modules`, `vendor`, `venv`, `__pycache__`, `dist`, `build`, `target`, all dot-folders, files over 1 MB, and credential files. `code index` prints a coverage line. Without coverage, do not claim a symbol does not exist.
- Re-indexing is incremental (path, size, modification time). 623 unchanged files take about 50 ms.
- **Anchors**: `--anchor path#Symbol` stores the symbol hash. `verify` compares it again later.
  - same hash: `ok`
  - changed hash: `anchor_drift` (warning). `gc --apply` marks the record `stale`.
  - symbol gone: `anchor_missing` (error)
  - After you review the record against the new code, run `alucidmem touch KEY`.
- A save with an anchor that does not resolve is refused.
- Levels 2 and 3 (call graph, change impact) are not built. See [Limits and roadmap](#limits-and-roadmap).

## Hygiene: verify and gc

### `verify` (read-only)

| Code | Severity | Meaning |
|---|---|---|
| `invalid` | error | A record header is not valid. |
| `secret` | error | A secret pattern is in a record body. |
| `anchor_missing` | error | The anchored symbol does not exist. |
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
| `read` | `mem_pack`, `mem_search`, `mem_get`, `mem_status`, `code_find`, `code_outline` |
| `work` | `read` plus `mem_save`, `mem_handoff` |
| `full` | `work` plus `mem_verify` |

Give `read` to review and test roles. Give `work` to roles that write. Tool failures return `isError: true` with a message the agent can act on.

### Configure a tool

```bash
alucidmem setup claude-code            # prints the JSON. Writes nothing.
alucidmem setup claude-code --apply    # merges into ./.mcp.json. Keeps a .bak-<time> copy.
alucidmem setup cursor --apply         # ./.cursor/mcp.json
alucidmem setup grok                   # Grok Build reads Claude/Cursor MCP files; check with its MCP view
alucidmem setup antigravity            # path taken from codebase-memory-mcp docs: verify it
alucidmem setup opencode               # print-only; verify the schema in OpenCode docs
alucidmem setup instructions           # the agent protocol to paste in AGENTS.md / CLAUDE.md
```

`--apply` only edits project-level files, merges with what is there, and refuses to touch a file that is not valid JSON. The generated command is the absolute path of the binary you ran.

If the client does not start the server inside your project folder, add the project to the arguments (`"args": ["mcp", "--profile", "work", "--dir", "/path/to/project"]`) or set `ALUCIDMEM_DIR=/path/to/project/.alucidmem` in the server environment.

### Agent protocol (what to tell your agents)

`alucidmem setup instructions` prints this text:

1. Start of session or after compaction: `mem_pack role=<role> epic=<slug> query=<task keywords>`.
2. Before changing code: `code_find` and `code_outline`. Look at `STALE` and `anchor_state`.
3. At every role hand-off: `mem_handoff epic role task step next [decisions files]`.
4. Durable knowledge only: `mem_save type topic body owner [anchor=path#symbol]`. Reuse the topic to update.
5. Never store secrets, raw logs or chat. Add a code comment only when memory does not already hold it.
6. End of spec: `mem_verify`. Fix errors. Re-verify stale records with `touch`, or supersede them.

## Use with asdd-skill and agrill-skill

`asdd-skill` requires alucidmem. If `.alucidmem/` is missing, it stops and offers `alucidmem init`. `agrill-skill` does not need alucidmem. It can hand its result over.

| Step in asdd | Call |
|---|---|
| Session start or after compaction (any role) | `mem_pack role epic query` |
| Planner, after spec approval | `mem_save feature topic=spec/<id>`, then `mem_handoff epic spec next=architect inv=...` |
| Architect | `mem_save` for architecture, adr, stack, skill, quality_profile, guardrail, function_rule (with anchors), then `mem_handoff next=implementer` |
| Implementer | `code_find` / `code_outline` before editing. After each task: `mem_handoff step decisions files next=review` |
| Review | `mem_pack role=review`. Check guardrails and anchors. `mem_handoff next=tester` or `implementer` |
| Tester | `mem_pack role=tester`, then `mem_handoff` with the result |
| Sentinel | `mem_pack role=sentinel`. `mem_save adr` for the pivot |
| Closure (planner) | `mem_verify` has 0 errors. `touch` or supersede stale records. `gc --apply`. `mem_handoff status=done` |

Handoff from agrill (per epic):

- `feature`, topic `epic/<slug>`, body `goal= scope= impact=<poc|mvp|prod|client-small|client-large|strategic> budget=<tokens|rounds> open_questions=`
- `glossary`, topic `term/<x>`
- `adr`, topic `grill/<slug>`

The planner reads them with `mem_search` or `mem_pack role=planner`.

Why this fits the 4-epic rule: each epic has its own active file. A subagent or fresh context for an epic starts with `mem_pack role=<role> epic=<slug>` and does not need the chat history of the other epics.

## Import, export, bridges

### Import an existing `.sdd-skill/`

```bash
alucidmem import sdd path/to/.sdd-skill            # plan only
alucidmem import sdd path/to/.sdd-skill --apply    # write records and the epic
```

- `context_ai.md` becomes an `architecture` record.
- `docs/constitution.md` and `baseline/ARCHITECTURE_ADR.md` are split at `## ` headings: one record per section (for example `adr/adr-013`, `constitution/iii-python-code`).
- `baseline/TECH_STACK.md` becomes `stack`. `docs/agents.md` becomes `reference`.
- `baseline/TECH_DEBT.md`, `baseline/DEV_LOG.md`, `history/decisions.log` become `log` records (last 200 lines).
- Each `specs/*/spec.md` becomes a `feature` record (first 60 lines).
- `state.md` becomes one epic. The three state dialects found in real projects are read: `key: value`, one-line `key=value`, and Spanish `**Spec activa:**` headings.
- Secrets are redacted. The source folder is never changed.

### Export

```bash
alucidmem export --to md > MEMORY.md       # human-readable document
alucidmem export --to json > memory.json
alucidmem export --to engram > engram.jsonl
```

The `engram` format is one JSON object per line with `title`, `type`, `scope`, `topic_key`, `content`. These are the arguments of Engram's `mem_save`, taken from its documentation. The file is not tested against a running Engram.

### codebase-memory-mcp bridge (optional)

```bash
alucidmem code callers asRecord
```

This runs `codebase-memory-mcp cli trace_path --direction inbound` for the project, if that tool is installed and the project is indexed there. Otherwise it fails with a clear message. alucidmem never needs it.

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
| `log_max_lines` | 200 | Lines kept in a `log` record. |
| `context_cap_tokens` | 60000 | Soft cap for all live records (`verify` warns). |

Environment: `ALUCIDMEM_DIR` points to a `.alucidmem` folder directly.

## Measured results

All numbers come from this repository's tests and pilots on 2026-12-11. Tokens are estimates (bytes / 4).

- **Resume cost** on replicas of real projects (old `.sdd-skill/` load, then `pack` with budget 1500 and a task query): 12,673 to 1,488 (apgd_temp), 9,806 to 996 (code_iopendeployer), 4,968 to 595 (tequitl-sat-documents). For go-sat-carta (no active epic) 3,797 to 1,767, which is not a like-for-like resume. A new project after a simulated compaction: 277.
- **Retrieval rubric**: 18 tasks, rubric written before the first run, ground truth taken from the original files. Final result 18/18 at 10/10. Earlier runs scored lower and found real problems (large blobs, budget overshoot, random ordering), all fixed. No second-model judge was used.
- **Code layer accuracy** against Python's `ast` on 4 real projects: recall 95.3% to 100%, end line exact 97.1% to 99.6%. TypeScript and Rust extractors have unit tests but were not measured on real code.
- **Speed**, 10,000 records: rebuild 0.49 s, no-op sync 33 ms, search 37 ms, pack 57 ms.
- **Bounded growth**: over 120 simulated specs the live context stops growing after the stale window and peaks at about half of the unbounded size.
- **Size**: static binary of about 8 MB. The MCP tool schemas for all 9 tools are about 820 tokens.

Reproduce:

```bash
make build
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
| `code callers` fails | The optional `codebase-memory-mcp` is not installed, or the project is not indexed in it. |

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
internal/code/        symbol extractors and anchors
internal/pack/        role bundles
internal/hygiene/     verify, gc, purge
internal/adapt/       import sdd, exports, codebase-memory bridge
internal/app/         service layer shared by CLI and MCP
internal/mcp/         MCP stdio server
internal/cli/         commands, setup, eval
evals/                fixed rubrics for the pilots
scripts/              pilot.sh, greenfield.sh
```

Design decisions and the frozen contract (schema v1) are in `ARCHITECTURE_ADR.md`. Stack and commands are in `TECH_STACK.md`. The change history is in `DEV_LOG.md`.

Tests cover: record format, upsert and supersede, secret handling, epic limits and caps, concurrent saves, extractors for 5 languages, anchors and drift, hygiene over 120 simulated specs, two Git branches merging, 10,000-record performance, MCP protocol and profiles, a state shared between an MCP session and the CLI, and `setup` merging with backups.

## Limits and roadmap

- **Code layer level 2 and 3** (call graph, change impact from a Git diff) are not built. In the 17 projects checked, codebase-memory was mentioned in only 3. The optional bridge covers callers when you need them.
- **Probable extractors**: Python, GDScript, TypeScript, JavaScript and Rust use light parsing. They can miss or invent a symbol in odd code (definitions inside strings or conditionals). Results show `conf=probable`.
- **Engram export** follows Engram's documented `mem_save` arguments but is untested against a running Engram.
- **Tool setup** for OpenCode, Grok Build and Antigravity is print-only or based on documentation of other tools. Verify against each tool's docs.
- **Not yet**: GitHub Releases and a Homebrew tap, a second-model judge for the evals, a test with two real users.
- Token numbers are estimates, not tokenizer counts.

## License

MIT. See [LICENSE](LICENSE).
