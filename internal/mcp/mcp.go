// Package mcp serves alucidmem over the Model Context Protocol (stdio,
// newline-delimited JSON-RPC 2.0). It uses only the standard library and
// exposes few tools with short descriptions to keep the token cost low.
package mcp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"

	"github.com/JMSolorzano-13/alucidmem/internal/app"
	"github.com/JMSolorzano-13/alucidmem/internal/store"
)

var supportedVersions = map[string]bool{"2024-11-05": true, "2025-03-26": true, "2025-06-18": true, "2025-11-25": true}

const defaultVersion = "2025-06-18"

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	profiles    []string
	run         func(a *app.App, args map[string]any) (string, error)
}

// Profiles lists the available tool profiles.
func Profiles() []string { return []string{"read", "work", "full"} }

func str(args map[string]any, k string) string {
	if v, ok := args[k].(string); ok {
		return v
	}
	return ""
}

func num(args map[string]any, k string, def int) int {
	if v, ok := args[k].(float64); ok {
		return int(v)
	}
	return def
}

func list(args map[string]any, k string) []string {
	var out []string
	if arr, ok := args[k].([]any); ok {
		for _, x := range arr {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

func schema(required []string, props map[string]any) map[string]any {
	s := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func s(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
func n(desc string) map[string]any { return map[string]any{"type": "integer", "description": desc} }
func sa(desc string) map[string]any {
	return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": desc}
}

func tools() []tool {
	read := []string{"read", "work", "full"}
	work := []string{"work", "full"}
	return []tool{
		{"mem_pack", "Context bundle for a role within a token budget. Call first.", schema([]string{"role"}, map[string]any{
			"role": s("planner|architect|implementer|review|tester|sentinel"), "epic": s("epic slug"), "query": s("task keywords"), "budget": n("token budget, default 1500")}), read,
			func(a *app.App, g map[string]any) (string, error) {
				return a.Pack(str(g, "role"), str(g, "epic"), str(g, "query"), num(g, "budget", 1500))
			}},
		{"mem_search", "Ranked search over context records.", schema([]string{"query"}, map[string]any{
			"query": s("keywords"), "types": sa("record types filter"), "limit": n("max hits")}), read,
			func(a *app.App, g map[string]any) (string, error) {
				return a.Search(str(g, "query"), list(g, "types"), num(g, "limit", 10))
			}},
		{"mem_get", "Full record by id or topic_key.", schema([]string{"key"}, map[string]any{"key": s("id or topic_key")}), read,
			func(a *app.App, g map[string]any) (string, error) { return a.Get(str(g, "key")) }},
		{"mem_status", "Memory summary and active epics.", schema(nil, map[string]any{}), read,
			func(a *app.App, g map[string]any) (string, error) { return a.Status() }},
		{"code_find", "Find symbols by name (substring or /regex/). Returns file, lines, hash, confidence.", schema([]string{"pattern"}, map[string]any{
			"pattern": s("name"), "limit": n("max results")}), read,
			func(a *app.App, g map[string]any) (string, error) {
				return a.CodeFind(str(g, "pattern"), num(g, "limit", 20))
			}},
		{"code_refs", "References of a name by file with enclosing symbol. See coverage line.", schema([]string{"name"}, map[string]any{
			"name": s("name or Type.name")}), read,
			func(a *app.App, g map[string]any) (string, error) { return a.CodeRefs(str(g, "name"), 60) }},
		{"code_callers", "Call sites of a name. See coverage line.", schema([]string{"name"}, map[string]any{
			"name": s("name or Type.name")}), read,
			func(a *app.App, g map[string]any) (string, error) { return a.CodeCallers(str(g, "name"), 60) }},
		{"code_outline", "Symbols of one file in source order.", schema([]string{"path"}, map[string]any{"path": s("repo-relative path")}), read,
			func(a *app.App, g map[string]any) (string, error) { return a.CodeOutline(str(g, "path")) }},
		{"mem_save", "Save or update a context record (topic_key upserts). Needs owner.", schema([]string{"type", "topic", "body", "owner"}, map[string]any{
			"type":  s("rule|guardrail|adr|architecture|feature|function_rule|log|stack|reference|glossary|skill|quality_profile"),
			"topic": s("stable topic_key"), "body": s("content, terse"), "owner": s("role"), "scope": s("project|epic:<slug>"),
			"anchor": s("path#symbol or path"), "supersedes": s("record id"), "source": s("origin")}), work,
			func(a *app.App, g map[string]any) (string, error) {
				return a.Save(app.SaveParams{Type: str(g, "type"), Topic: str(g, "topic"), Body: str(g, "body"), Owner: str(g, "owner"),
					Scope: str(g, "scope"), Anchor: str(g, "anchor"), Supersedes: str(g, "supersedes"), Source: str(g, "source")})
			}},
		{"mem_handoff", "Update active epic state at a role hand-off.", schema([]string{"epic"}, map[string]any{
			"epic": s("slug"), "status": s("active|done|archived"), "role": s("role"), "task": s("current task"), "step": s("step"),
			"next": s("next action"), "spec": s("spec id"), "inv": s("immutable invariants line"),
			"size": s("trivial|normal|major"), "impact": s("poc|mvp|prod|client-small|client-large|strategic"),
			"lane": s("none|seq|parallel"), "budget": s("<=60 chars"), "ft": s("yes|no"),
			"decisions": sa("new decisions"), "blockers": sa("new blockers"), "files": sa("touched files")}), work,
			func(a *app.App, g map[string]any) (string, error) {
				return a.Handoff(store.HandoffInput{Epic: str(g, "epic"), Status: str(g, "status"), Role: str(g, "role"), Task: str(g, "task"),
					Step: str(g, "step"), Next: str(g, "next"), Spec: str(g, "spec"), Inv: str(g, "inv"),
					Size: str(g, "size"), Impact: str(g, "impact"), Lane: str(g, "lane"), Budget: str(g, "budget"), FT: str(g, "ft"),
					Decisions: list(g, "decisions"), Blockers: list(g, "blockers"), Files: list(g, "files")})
			}},
		{"mem_verify", "Health check: drift, stale, limits, secrets (read-only).", schema(nil, map[string]any{}), []string{"full"},
			func(a *app.App, g map[string]any) (string, error) { out, _, err := a.Verify(); return out, err }},
	}
}

// Serve runs the stdio loop until input closes.
func Serve(a *app.App, profile, version string, in io.Reader, out io.Writer) error {
	var avail []tool
	for _, t := range tools() {
		for _, p := range t.profiles {
			if p == profile {
				avail = append(avail, t)
			}
		}
	}
	if len(avail) == 0 {
		return fmt.Errorf("mcp: unknown profile %q", profile)
	}
	byName := map[string]tool{}
	for _, t := range avail {
		byName[t.Name] = t
	}
	enc := json.NewEncoder(out)
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	reply := func(id json.RawMessage, result any, e *rpcError) error {
		return enc.Encode(response{JSONRPC: "2.0", ID: id, Result: result, Error: e})
	}
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var req request
		if err := json.Unmarshal(line, &req); err != nil {
			if err := reply(json.RawMessage("null"), nil, &rpcError{-32700, "parse error"}); err != nil {
				return err
			}
			continue
		}
		isNotification := len(req.ID) == 0
		switch req.Method {
		case "initialize":
			var p struct {
				ProtocolVersion string `json:"protocolVersion"`
			}
			_ = json.Unmarshal(req.Params, &p)
			v := defaultVersion
			if supportedVersions[p.ProtocolVersion] {
				v = p.ProtocolVersion
			}
			if err := reply(req.ID, map[string]any{
				"protocolVersion": v,
				"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
				"serverInfo":      map[string]any{"name": "alucidmem", "version": version},
			}, nil); err != nil {
				return err
			}
		case "ping":
			if err := reply(req.ID, map[string]any{}, nil); err != nil {
				return err
			}
		case "tools/list":
			sort.Slice(avail, func(i, j int) bool { return avail[i].Name < avail[j].Name })
			if err := reply(req.ID, map[string]any{"tools": avail}, nil); err != nil {
				return err
			}
		case "tools/call":
			var p struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			}
			if err := json.Unmarshal(req.Params, &p); err != nil {
				if err := reply(req.ID, nil, &rpcError{-32602, "invalid params"}); err != nil {
					return err
				}
				continue
			}
			t, ok := byName[p.Name]
			if !ok {
				if err := reply(req.ID, nil, &rpcError{-32602, "unknown tool " + p.Name}); err != nil {
					return err
				}
				continue
			}
			text, err := t.run(a, p.Arguments)
			isErr := err != nil
			if isErr {
				text = err.Error()
			}
			if err := reply(req.ID, map[string]any{"content": []map[string]any{{"type": "text", "text": text}}, "isError": isErr}, nil); err != nil {
				return err
			}
		default:
			if isNotification {
				continue
			}
			if err := reply(req.ID, nil, &rpcError{-32601, "method not found: " + req.Method}); err != nil {
				return err
			}
		}
	}
	if err := sc.Err(); err != nil {
		fmt.Fprintln(os.Stderr, "alucidmem mcp: read error:", err)
		return err
	}
	return nil
}
