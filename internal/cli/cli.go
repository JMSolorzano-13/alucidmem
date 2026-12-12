// Package cli parses commands and delegates to the app layer.
package cli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/JMSolorzano-13/alucidmem/internal/adapt"
	"github.com/JMSolorzano-13/alucidmem/internal/app"
	"github.com/JMSolorzano-13/alucidmem/internal/hygiene"
	"github.com/JMSolorzano-13/alucidmem/internal/mcp"
	"github.com/JMSolorzano-13/alucidmem/internal/pack"
	"github.com/JMSolorzano-13/alucidmem/internal/store"
)

// Version is overridden at build time with -ldflags.
var Version = "0.2.0"

const usage = `alucidmem - memory for AI dev agents (active epics + project context)

  init [--project NAME]                     create .alucidmem/
  status | epics | timeline [--limit N]
  save --type T --topic K --owner R [--scope S] [--anchor path#sym] [--supersedes ID] [--source X] [--redact] [--body TEXT | stdin]
  get KEY | touch KEY | search QUERY [--type T]... [--limit N]
  pack --role R [--epic E] [--query Q] [--budget N]
  handoff --epic E [--status S --role R --task T --step S --next N --spec ID --inv L] [--decision D]... [--blocker B]... [--file F]... [--clear-blockers] [--force-inv]
                    [--size trivial|normal|major] [--impact poc|mvp|prod|client-small|client-large|strategic]
                    [--lane none|seq|parallel] [--budget TEXT<=60] [--ft yes|no]
  code index | outline PATH | find PATTERN | refs NAME | callers NAME [--limit N] | comments [PATH...] [--tag PREFIX]...
  verify                                    read-only health check (exit 1 on errors)
  gc [--apply] | purge-archive --days N [--apply --yes] | rebuild | migrate
  import sdd PATH [--apply]                 import an .sdd-skill folder (dry-run by default)
  export --to md|json|engram
  setup TOOL [--apply] | setup instructions
  mcp [--profile read|work|full]
  eval run TASKS.json [--role R]
  version

global flags per command: --format agent|human  --dir PATH
roles: ` + "planner architect implementer review tester sentinel" + `
types: ` + "rule guardrail adr architecture feature function_rule log stack reference glossary skill quality_profile"

type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

type env struct {
	out, errw io.Writer
	in        io.Reader
}

type common struct {
	fs     *flag.FlagSet
	format *string
	dir    *string
	pos    []string
}

// parse accepts flags before, between and after positional arguments.
func (c *common) parse(args []string) error {
	pos, err := parseInterspersed(c.fs, args)
	c.pos = pos
	return err
}

func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return pos, nil
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func newFS(name string, e env) *common {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(e.errw)
	return &common{fs: fs, format: fs.String("format", "agent", "agent|human"), dir: fs.String("dir", ".", "start directory")}
}

func (c *common) open() (*app.App, error) {
	st, err := store.Find(*c.dir)
	if err != nil {
		return nil, err
	}
	return app.New(st, *c.format)
}

// Run executes one CLI invocation and returns the process exit code.
func Run(args []string, in io.Reader, out, errw io.Writer) int {
	e := env{out: out, errw: errw, in: in}
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprintln(out, usage)
		return 0
	}
	code, err := dispatch(args[0], args[1:], e)
	if err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(errw, "error:", err)
		}
		if code == 0 {
			code = 1
		}
	}
	return code
}

func readBody(e env, flagBody string) (string, error) {
	if flagBody != "" {
		return flagBody, nil
	}
	if f, ok := e.in.(*os.File); ok {
		if st, err := f.Stat(); err == nil && st.Mode()&os.ModeCharDevice != 0 {
			return "", errors.New("no body: use --body or pipe text on stdin")
		}
	}
	data, err := io.ReadAll(io.LimitReader(e.in, 1<<20))
	if err != nil {
		return "", fmt.Errorf("read stdin: %w", err)
	}
	return strings.TrimSpace(string(data)), nil
}

func dispatch(cmd string, args []string, e env) (int, error) {
	switch cmd {
	case "version":
		fmt.Fprintln(e.out, "alucidmem", Version)
		return 0, nil
	case "init":
		c := newFS("init", e)
		project := c.fs.String("project", "", "project name")
		if err := c.parse(args); err != nil {
			return 2, err
		}
		root, err := filepath.Abs(*c.dir)
		if err != nil {
			return 1, err
		}
		st, err := store.Init(root, *project)
		if err != nil {
			return 1, err
		}
		fmt.Fprintf(e.out, "INIT project=%s dir=%s schema=%d\n", st.Cfg.Project, st.Dir, st.Cfg.SchemaVersion)
		return 0, nil
	case "setup":
		return setup(args, e)
	case "mcp":
		c := newFS("mcp", e)
		profile := c.fs.String("profile", "full", "read|work|full")
		if err := c.parse(args); err != nil {
			return 2, err
		}
		a, err := c.open()
		if err != nil {
			return 1, err
		}
		defer a.Close()
		return 0, mcp.Serve(a, *profile, Version, e.in, e.out)
	}
	c := newFS(cmd, e)
	switch cmd {
	case "status", "epics", "timeline", "rebuild", "migrate", "verify":
		limit := c.fs.Int("limit", 15, "max lines")
		if err := c.parse(args); err != nil {
			return 2, err
		}
		a, err := c.open()
		if err != nil {
			return 1, err
		}
		defer a.Close()
		switch cmd {
		case "status":
			return emit(e, res(a.Status()))
		case "epics":
			return emit(e, res(a.Epics()))
		case "timeline":
			return emit(e, res(a.Timeline(*limit)))
		case "rebuild":
			return emit(e, res(a.Rebuild()))
		case "migrate":
			from, to, err := a.St.Migrate()
			if err != nil {
				return 1, err
			}
			fmt.Fprintf(e.out, "MIGRATED schema %d -> %d\n", from, to)
			return 0, nil
		default:
			text, errs, err := a.Verify()
			if err != nil {
				return 1, err
			}
			fmt.Fprint(e.out, text)
			if errs > 0 {
				return 1, nil
			}
			return 0, nil
		}
	case "save":
		var p app.SaveParams
		body := c.fs.String("body", "", "record body (or stdin)")
		c.fs.StringVar(&p.Type, "type", "", "record type")
		c.fs.StringVar(&p.Topic, "topic", "", "stable topic_key")
		c.fs.StringVar(&p.Owner, "owner", "", "owning role")
		c.fs.StringVar(&p.Scope, "scope", "", "project|epic:slug")
		c.fs.StringVar(&p.Anchor, "anchor", "", "path#symbol or path")
		c.fs.StringVar(&p.Supersedes, "supersedes", "", "record id")
		c.fs.StringVar(&p.Source, "source", "", "origin")
		c.fs.StringVar(&p.Status, "status", "", "active|stale")
		c.fs.BoolVar(&p.Redact, "redact", false, "redact secrets instead of rejecting")
		if err := c.parse(args); err != nil {
			return 2, err
		}
		b, err := readBody(e, *body)
		if err != nil {
			return 2, err
		}
		p.Body = b
		a, err := c.open()
		if err != nil {
			return 1, err
		}
		defer a.Close()
		return emit(e, res(a.Save(p)))
	case "get", "touch":
		if err := c.parse(args); err != nil {
			return 2, err
		}
		if len(c.pos) != 1 {
			return 2, fmt.Errorf("%s needs one KEY", cmd)
		}
		a, err := c.open()
		if err != nil {
			return 1, err
		}
		defer a.Close()
		if cmd == "get" {
			return emit(e, res(a.Get(c.pos[0])))
		}
		return emit(e, res(a.Touch(c.pos[0])))
	case "search":
		var types multi
		c.fs.Var(&types, "type", "type filter (repeatable)")
		limit := c.fs.Int("limit", 10, "max hits")
		if err := c.parse(args); err != nil {
			return 2, err
		}
		a, err := c.open()
		if err != nil {
			return 1, err
		}
		defer a.Close()
		return emit(e, res(a.Search(strings.Join(c.pos, " "), types, *limit)))
	case "pack":
		role := c.fs.String("role", "", "role")
		epic := c.fs.String("epic", "", "epic slug")
		query := c.fs.String("query", "", "keywords")
		budget := c.fs.Int("budget", 1500, "token budget")
		if err := c.parse(args); err != nil {
			return 2, err
		}
		if *role == "" {
			return 2, fmt.Errorf("--role required (%s)", strings.Join(pack.Roles(), ","))
		}
		a, err := c.open()
		if err != nil {
			return 1, err
		}
		defer a.Close()
		return emit(e, res(a.Pack(*role, *epic, *query, *budget)))
	case "handoff":
		var in store.HandoffInput
		var dec, blk, files multi
		c.fs.StringVar(&in.Epic, "epic", "", "epic slug")
		c.fs.StringVar(&in.Status, "status", "", "active|done|archived")
		c.fs.StringVar(&in.Role, "role", "", "role")
		c.fs.StringVar(&in.Task, "task", "", "task")
		c.fs.StringVar(&in.Step, "step", "", "step")
		c.fs.StringVar(&in.Next, "next", "", "next action")
		c.fs.StringVar(&in.Spec, "spec", "", "spec id")
		c.fs.StringVar(&in.Session, "session", "", "session id")
		c.fs.StringVar(&in.Inv, "inv", "", "invariants line")
		c.fs.BoolVar(&in.ForceInv, "force-inv", false, "override invariants")
		c.fs.StringVar(&in.Size, "size", "", "trivial|normal|major")
		c.fs.StringVar(&in.Impact, "impact", "", "poc|mvp|prod|client-small|client-large|strategic")
		c.fs.StringVar(&in.Lane, "lane", "", "none|seq|parallel")
		c.fs.StringVar(&in.Budget, "budget", "", "free text, max 60 chars (e.g. tokens=200k rounds=3)")
		c.fs.StringVar(&in.FT, "ft", "", "yes|no")
		c.fs.BoolVar(&in.ClearBlock, "clear-blockers", false, "clear blockers first")
		c.fs.Var(&dec, "decision", "decision (repeatable)")
		c.fs.Var(&blk, "blocker", "blocker (repeatable)")
		c.fs.Var(&files, "file", "touched file (repeatable)")
		if err := c.parse(args); err != nil {
			return 2, err
		}
		in.Decisions, in.Blockers, in.Files = dec, blk, files
		a, err := c.open()
		if err != nil {
			return 1, err
		}
		defer a.Close()
		return emit(e, res(a.Handoff(in)))
	case "code":
		limit := c.fs.Int("limit", 0, "max rows for refs, callers, comments")
		var tags multi
		c.fs.Var(&tags, "tag", "comment tag prefix for `code comments` (repeatable)")
		if err := c.parse(args); err != nil {
			return 2, err
		}
		if len(c.pos) < 1 {
			return 2, errors.New("code needs: index | outline PATH | find PATTERN | refs NAME | callers NAME | comments [PATH...]")
		}
		a, err := c.open()
		if err != nil {
			return 1, err
		}
		defer a.Close()
		sub, rest := c.pos[0], strings.Join(c.pos[1:], " ")
		switch sub {
		case "index":
			return emit(e, res(a.CodeIndex()))
		case "outline":
			return emit(e, res(a.CodeOutline(rest)))
		case "find":
			return emit(e, res(a.CodeFind(rest, 20)))
		case "refs", "callers":
			if len(c.pos) != 2 {
				return 2, fmt.Errorf("code %s needs one NAME", sub)
			}
			if sub == "callers" {
				return emit(e, res(a.CodeCallers(c.pos[1], *limit)))
			}
			return emit(e, res(a.CodeRefs(c.pos[1], *limit)))
		case "comments":
			return emit(e, res(a.CodeComments(c.pos[1:], tags, *limit)))
		}
		return 2, fmt.Errorf("unknown code subcommand %q", sub)
	case "gc":
		apply := c.fs.Bool("apply", false, "perform the actions")
		if err := c.parse(args); err != nil {
			return 2, err
		}
		a, err := c.open()
		if err != nil {
			return 1, err
		}
		defer a.Close()
		return emit(e, res(a.GC(*apply)))
	case "purge-archive":
		days := c.fs.Int("days", 365, "delete archive folders older than N days")
		apply := c.fs.Bool("apply", false, "delete")
		yes := c.fs.Bool("yes", false, "confirm permanent deletion")
		if err := c.parse(args); err != nil {
			return 2, err
		}
		a, err := c.open()
		if err != nil {
			return 1, err
		}
		defer a.Close()
		if *apply && !*yes {
			return 2, errors.New("permanent deletion needs --apply --yes")
		}
		gone, err := hygiene.PurgeArchive(a.St, *days, *apply && *yes)
		if err != nil {
			return 1, err
		}
		mode := "DRY-RUN"
		if *apply && *yes {
			mode = "DELETED"
		}
		fmt.Fprintf(e.out, "PURGE %s folders=%d %s\n", mode, len(gone), strings.Join(gone, ","))
		return 0, nil
	case "import":
		apply := c.fs.Bool("apply", false, "write records")
		if err := c.parse(args); err != nil {
			return 2, err
		}
		if len(c.pos) != 2 || c.pos[0] != "sdd" {
			return 2, errors.New("usage: import sdd PATH [--apply]")
		}
		a, err := c.open()
		if err != nil {
			return 1, err
		}
		defer a.Close()
		plan, err := adapt.ImportSDD(a.St, c.pos[1], *apply)
		if err != nil {
			return 1, err
		}
		mode := "PLAN (dry run, nothing written; add --apply)"
		if *apply {
			mode = "IMPORTED"
		}
		total := 0
		counts := map[string]int{}
		for _, p := range plan {
			counts[p.Kind]++
		}
		fmt.Fprintf(e.out, "IMPORT_SDD %s items=%d records=%d epics=%d skipped=%d hints=%d\n", mode,
			len(plan), counts[adapt.KindRecord], counts[adapt.KindEpic], counts[adapt.KindSkipped], counts[adapt.KindHint])
		for _, p := range plan {
			total += p.Tokens
			fmt.Fprintf(e.out, "  %s %s %s tok=%d %s\n", p.Kind, p.Type, p.Topic, p.Tokens, p.Note)
		}
		fmt.Fprintf(e.out, "  total_tok=%d\n", total)
		return 0, nil
	case "export":
		to := c.fs.String("to", "md", "md|json|engram")
		if err := c.parse(args); err != nil {
			return 2, err
		}
		a, err := c.open()
		if err != nil {
			return 1, err
		}
		defer a.Close()
		switch *to {
		case "md":
			s, err := adapt.ExportMarkdown(a.St)
			if err != nil {
				return 1, err
			}
			fmt.Fprint(e.out, s)
		case "json":
			b, err := adapt.ExportJSON(a.St)
			if err != nil {
				return 1, err
			}
			fmt.Fprintln(e.out, string(b))
		case "engram":
			b, err := adapt.ExportEngram(a.St)
			if err != nil {
				return 1, err
			}
			fmt.Fprint(e.out, string(b))
		default:
			return 2, fmt.Errorf("unknown export target %q", *to)
		}
		return 0, nil
	case "eval":
		return evalCmd(c, args, e)
	}
	fmt.Fprintln(e.errw, "unknown command:", cmd)
	fmt.Fprintln(e.errw, usage)
	return 2, nil
}

type result struct {
	text string
	err  error
}

func res(text string, err error) result { return result{text, err} }

func emit(e env, r result) (int, error) {
	if r.err != nil {
		return 1, r.err
	}
	fmt.Fprint(e.out, r.text)
	return 0, nil
}

func setup(args []string, e env) (int, error) {
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	fs.SetOutput(e.errw)
	apply := fs.Bool("apply", false, "write project-level config with backup")
	profile := fs.String("profile", "work", "mcp profile")
	dir := fs.String("dir", ".", "project directory")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return 2, err
	}
	if len(pos) != 1 {
		return 2, errors.New("usage: setup claude-code|cursor|opencode|grok|antigravity|instructions [--apply]")
	}
	bin, err := os.Executable()
	if err != nil {
		return 1, fmt.Errorf("resolve binary: %w", err)
	}
	tool := pos[0]
	servers := map[string]any{"mcpServers": map[string]any{"alucidmem": map[string]any{"command": bin, "args": []string{"mcp", "--profile", *profile}}}}
	switch tool {
	case "instructions":
		fmt.Fprint(e.out, instructions)
		return 0, nil
	case "claude-code", "cursor", "grok", "antigravity":
		rel := map[string]string{"claude-code": ".mcp.json", "cursor": filepath.Join(".cursor", "mcp.json"),
			"grok": ".mcp.json", "antigravity": filepath.Join(".gemini", "config", "mcp_config.json")}[tool]
		note := map[string]string{
			"claude-code": "project-scope MCP file",
			"cursor":      "project-scope MCP file",
			"grok":        "Grok Build reads Claude/Cursor MCP files through its compat layer; verify with its /mcp view",
			"antigravity": "path not verified against Antigravity docs; check it",
		}[tool]
		path := filepath.Join(*dir, rel)
		fmt.Fprintf(e.out, "SETUP %s file=%s (%s)\n", tool, path, note)
		if !*apply {
			b, _ := json.MarshalIndent(servers, "", "  ")
			fmt.Fprintln(e.out, string(b))
			fmt.Fprintln(e.out, "dry-run: add --apply to merge this into the file (backup kept)")
			return 0, nil
		}
		return 0, mergeMCPFile(path, servers, e.out)
	case "opencode":
		b, _ := json.MarshalIndent(map[string]any{"mcp": map[string]any{"alucidmem": map[string]any{
			"type": "local", "command": []string{bin, "mcp", "--profile", *profile}, "enabled": true}}}, "", "  ")
		fmt.Fprintf(e.out, "SETUP opencode: merge into opencode.json (print-only; verify schema against OpenCode docs)\n%s\n", b)
		return 0, nil
	}
	return 2, fmt.Errorf("unknown tool %q", tool)
}

func mergeMCPFile(path string, add map[string]any, out io.Writer) error {
	doc := map[string]any{}
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		if err := json.Unmarshal(data, &doc); err != nil {
			return fmt.Errorf("existing %s is not valid JSON; fix it first: %w", path, err)
		}
		bak := path + ".bak-" + time.Now().Format("20060102-150405")
		if err := os.WriteFile(bak, data, 0o600); err != nil {
			return fmt.Errorf("backup: %w", err)
		}
		fmt.Fprintln(out, "backup:", bak)
	case errors.Is(err, os.ErrNotExist):
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return fmt.Errorf("mkdir: %w", err)
		}
	default:
		return fmt.Errorf("read %s: %w", path, err)
	}
	servers, _ := doc["mcpServers"].(map[string]any)
	if servers == nil {
		servers = map[string]any{}
	}
	for k, v := range add["mcpServers"].(map[string]any) {
		servers[k] = v
	}
	doc["mcpServers"] = servers
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return fmt.Errorf("encode: %w", err)
	}
	if err := store.AtomicWrite(path, append(b, '\n')); err != nil {
		return err
	}
	fmt.Fprintln(out, "written:", path)
	return nil
}

const instructions = `alucidmem agent protocol (add to AGENTS.md / CLAUDE.md / rules)
1 start of session or after compaction: mem_pack role=<role> epic=<slug> query=<task keywords>
2 before changing code: code_find / code_outline; impact of a change: code_callers / code_refs NAME (read the COVERAGE line: absence of results is not proof of absence); check STALE and anchor_state
3 at every role hand-off: mem_handoff epic=<slug> role task step next [decisions files]; sizing at planning: size=trivial|normal|major impact=poc|mvp|prod|client-small|client-large|strategic lane=none|seq|parallel budget=<=60 chars ft=yes|no
4 durable knowledge only: mem_save type topic body owner [anchor=path#symbol]; reuse topic to update; guardrail and skill bodies need a CHECK: line; max_skills applies
5 never store secrets, raw logs or chat; comments in code only if not already in memory
6 end of spec: mem_verify; fix errors; stale records: re-verify with touch or supersede
` + "\n"
