// Package adapt connects alucidmem with existing artifacts: import from an
// sdd-skill folder, export to portable formats, and an optional bridge to
// codebase-memory-mcp. None of these is required to use alucidmem.
package adapt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/JMSolorzano-13/alucidmem/internal/rec"
	"github.com/JMSolorzano-13/alucidmem/internal/redact"
	"github.com/JMSolorzano-13/alucidmem/internal/store"
)

// Planned is one item an import would create.
type Planned struct {
	Kind   string // record | epic
	Type   string
	Topic  string
	Source string
	Tokens int
	Note   string
}

type mapping struct {
	file  string
	typ   string
	topic string
	owner string
	tail  bool // keep only the last LogMaxLines lines
	split bool // one record per `## ` section (better retrieval units)
}

var sddMap = []mapping{
	{"context_ai.md", "architecture", "import/context_ai", "architect", false, false},
	{"docs/constitution.md", "rule", "constitution", "architect", false, true},
	{"baseline/TECH_STACK.md", "stack", "tech_stack", "architect", false, false},
	{"baseline/ARCHITECTURE_ADR.md", "adr", "adr", "architect", false, true},
	{"baseline/TECH_DEBT.md", "log", "tech_debt", "planner", true, false},
	{"baseline/DEV_LOG.md", "log", "dev_log", "implementer", true, false},
	{"history/decisions.log", "log", "decisions_log", "planner", true, false},
	{"docs/agents.md", "reference", "sdd_agents", "architect", false, false},
}

const maxBodyChars = 12000

var slugBad = regexp.MustCompile(`[^a-z0-9_-]+`)

func slug(s string) string {
	s = strings.Trim(slugBad.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if len(s) > 40 {
		s = strings.Trim(s[:40], "-")
	}
	return s
}

type chunk struct{ key, body string }

var adrRe = regexp.MustCompile(`(?i)\bADR-\d+\b`)

// splitSections cuts a document at `## ` headings. The chunk key is the ADR id
// when the heading has one, otherwise a slug of the heading.
func splitSections(text string) []chunk {
	var out []chunk
	var cur []string
	key := ""
	flush := func() {
		body := strings.TrimSpace(strings.Join(cur, "\n"))
		if key != "" && body != "" {
			if len(body) > 3000 {
				body = body[:3000] + "\n...[truncated on import]"
			}
			out = append(out, chunk{key, body})
		}
		cur = nil
	}
	seen := map[string]int{}
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(line, "## ") {
			flush()
			h := strings.TrimSpace(strings.TrimPrefix(line, "## "))
			if m := adrRe.FindString(h); m != "" {
				key = strings.ToLower(m)
			} else {
				key = slug(h)
			}
			if key == "" {
				key = "section"
			}
			seen[key]++
			if seen[key] > 1 {
				key = fmt.Sprintf("%s-%d", key, seen[key])
			}
		}
		cur = append(cur, line)
	}
	flush()
	return out
}

func capBody(s string, tail bool, maxLines int) string {
	if tail {
		lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
		if len(lines) > maxLines {
			lines = lines[len(lines)-maxLines:]
		}
		s = strings.Join(lines, "\n")
	}
	if len(s) > maxBodyChars {
		s = s[:maxBodyChars] + "\n...[truncated on import]"
	}
	return s
}

// ImportSDD reads an .sdd-skill folder and creates records and one epic.
// It never modifies the source. With apply=false it only reports the plan.
func ImportSDD(st *store.Store, sddDir string, apply bool) ([]Planned, error) {
	if info, err := os.Stat(sddDir); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("adapt: %q is not a directory", sddDir)
	}
	var plan []Planned
	emit := func(m mapping, body, src string) error {
		body = strings.TrimSpace(body)
		if body == "" {
			return nil
		}
		body = capBody(body, m.tail, st.Cfg.LogMaxLines)
		cleaned := redact.Redact(body)
		note := ""
		if cleaned != body {
			note = "secrets redacted"
		}
		p := Planned{Kind: "record", Type: m.typ, Topic: m.topic, Source: src, Tokens: rec.EstimateTokens(cleaned), Note: note}
		plan = append(plan, p)
		if !apply {
			return nil
		}
		_, err := st.Save(&rec.Record{Type: m.typ, Topic: m.topic, Owner: m.owner, Source: ".sdd-skill/" + src, Body: cleaned}, store.SaveOpts{Redact: true})
		return err
	}
	for _, m := range sddMap {
		data, err := os.ReadFile(filepath.Join(sddDir, m.file))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("adapt: read %s: %w", m.file, err)
		}
		if m.split {
			chunks := splitSections(string(data))
			if len(chunks) >= 2 {
				for _, c := range chunks {
					mm := m
					mm.topic = m.topic + "/" + c.key
					if err := emit(mm, c.body, m.file); err != nil {
						return nil, err
					}
				}
				continue
			}
		}
		if err := emit(m, string(data), m.file); err != nil {
			return nil, err
		}
	}
	specs, _ := filepath.Glob(filepath.Join(sddDir, "specs", "*", "spec.md"))
	sort.Strings(specs)
	for _, sp := range specs {
		data, err := os.ReadFile(sp)
		if err != nil {
			return nil, fmt.Errorf("adapt: read %s: %w", sp, err)
		}
		lines := strings.Split(string(data), "\n")
		if len(lines) > 60 {
			lines = lines[:60]
		}
		id := filepath.Base(filepath.Dir(sp))
		rel, _ := filepath.Rel(sddDir, sp)
		if err := emit(mapping{typ: "feature", topic: "spec/" + id, owner: "planner"}, strings.Join(lines, "\n"), filepath.ToSlash(rel)); err != nil {
			return nil, err
		}
	}
	if data, err := os.ReadFile(filepath.Join(sddDir, "state.md")); err == nil {
		in, p := epicFromState(string(data))
		plan = append(plan, p)
		if apply {
			if _, _, err := st.Handoff(in); err != nil {
				return nil, err
			}
		}
	}
	return plan, nil
}

var pairRe = regexp.MustCompile(`(\w+)=("[^"]*"|\S+)`)

var stateKeys = map[string]string{
	"current_role": "role", "role": "role", "rol actual": "role", "rol": "role",
	"current_task": "task", "task": "task", "tarea actual": "task", "tarea": "task",
	"next_role": "next", "next": "next", "próximo rol": "next", "proximo rol": "next",
	"spec_active": "spec", "spec": "spec", "spec activa": "spec", "spec_id": "spec",
	"status": "status", "inv": "inv",
}

// epicFromState reads the three state.md dialects found in real projects:
// `key: value` lines, one-line `key=value` pairs, and Spanish `**Key:** value`.
func epicFromState(text string) (store.HandoffInput, Planned) {
	kv := map[string]string{}
	var notes []string
	inNotes := false
	set := func(k, v string) {
		k = stateKeys[strings.ToLower(strings.TrimSpace(k))]
		v = strings.Trim(strings.TrimSpace(v), `"`)
		if k != "" && v != "" && kv[k] == "" {
			kv[k] = v
		}
	}
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(strings.TrimRight(raw, "\r"))
		switch {
		case strings.HasPrefix(line, "## Notes"), strings.HasPrefix(line, "notes:"):
			inNotes = true
			if v, ok := strings.CutPrefix(line, "notes:"); ok && strings.TrimSpace(v) != "" {
				notes = append(notes, strings.TrimSpace(v))
			}
			continue
		case strings.HasPrefix(line, "## "), strings.HasPrefix(line, "---"):
			inNotes = false
		case inNotes && strings.HasPrefix(line, "- "):
			notes = append(notes, strings.TrimPrefix(line, "- "))
			continue
		}
		clean := strings.ReplaceAll(strings.TrimLeft(line, "#- "), "**", "")
		if strings.HasPrefix(clean, "role=") || strings.HasPrefix(clean, "spec=") {
			for _, m := range pairRe.FindAllStringSubmatch(clean, -1) {
				set(m[1], m[2])
			}
			continue
		}
		if k, v, ok := strings.Cut(clean, ":"); ok {
			set(k, v)
		}
	}
	name := slug(kv["spec"])
	if name == "" || name == "none" || name == "null" {
		name = "main"
	}
	status := "active"
	switch strings.ToUpper(kv["status"]) {
	case "COMPLETED", "CLOSED", "DONE":
		status = "done"
	}
	role := strings.TrimPrefix(kv["role"], "@")
	if role == "none" || role == "awaiting_user_command" {
		role = ""
	}
	next := strings.TrimPrefix(kv["next"], "@")
	if next == "none" {
		next = ""
	}
	in := store.HandoffInput{Epic: name, Status: status, Role: role, Task: cut(kv["task"], 200),
		Next: cut(next, 120), Spec: cut(kv["spec"], 120), Inv: cut(kv["inv"], 400)}
	if len(notes) > 5 {
		notes = notes[len(notes)-5:]
	}
	for _, n := range notes {
		in.Decisions = append(in.Decisions, cut(redact.Redact(n), 160))
	}
	return in, Planned{Kind: "epic", Topic: name, Source: "state.md", Note: "status=" + status}
}

func cut(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// ExportJSON returns every record as indented JSON.
func ExportJSON(st *store.Store) ([]byte, error) {
	all, err := st.List("")
	if err != nil {
		return nil, err
	}
	type out struct {
		ID, Type, Topic, Owner, Status, Scope, LastVerified, Source, Anchor string
		Tokens                                                              int
		Body                                                                string
	}
	list := make([]out, 0, len(all))
	for _, r := range all {
		list = append(list, out{r.ID, r.Type, r.Topic, r.Owner, r.Status, r.Scope, r.LastVerified, r.Source, r.Anchor, r.Tokens, r.Body})
	}
	return json.MarshalIndent(list, "", "  ")
}

// ExportMarkdown renders a human-readable document of the whole memory.
func ExportMarkdown(st *store.Store) (string, error) {
	all, err := st.List("")
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# %s memory\n\n", st.Cfg.Project)
	cur := ""
	for _, r := range all {
		if r.Status == "superseded" || r.Status == "archived" {
			continue
		}
		if r.Type != cur {
			cur = r.Type
			fmt.Fprintf(&b, "\n## %s\n\n", cur)
		}
		fmt.Fprintf(&b, "### %s (%s, verified %s)\n\n%s\n\n", r.Topic, r.ID, r.LastVerified, r.Body)
	}
	return b.String(), nil
}

var engramType = map[string]string{
	"adr": "decision", "architecture": "architecture", "rule": "pattern", "guardrail": "pattern",
	"function_rule": "pattern", "quality_profile": "pattern", "stack": "config", "feature": "discovery",
	"reference": "discovery", "glossary": "learning", "skill": "learning", "log": "learning",
}

// ExportEngram returns JSON lines shaped like Engram mem_save arguments
// (title, type, scope, topic_key, content), per Engram DOCS.md.
func ExportEngram(st *store.Store) ([]byte, error) {
	all, err := st.List("")
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, r := range all {
		if r.Status == "superseded" || r.Status == "archived" {
			continue
		}
		where := r.Anchor
		if where == "" {
			where = r.Source
		}
		body := r.Body
		if len(body) > 1500 {
			body = body[:1500] + "..."
		}
		content := fmt.Sprintf("**What**: %s\n**Why**: %s record `%s` owned by %s\n**Where**: %s\n**Learned**: verified %s", body, r.Type, r.ID, r.Owner, where, r.LastVerified)
		if err := enc.Encode(map[string]string{
			"title": r.Topic, "type": engramType[r.Type], "scope": "project",
			"topic_key": r.Type + "/" + r.Topic, "content": content,
		}); err != nil {
			return nil, fmt.Errorf("adapt: encode engram: %w", err)
		}
	}
	return buf.Bytes(), nil
}

// CBMCallers asks codebase-memory-mcp (if installed and project indexed) who
// calls a function. Returns a clear error when the optional tool is absent.
func CBMCallers(root, function string) (string, error) {
	bin, err := exec.LookPath("codebase-memory-mcp")
	if err != nil {
		return "", errors.New("adapt: codebase-memory-mcp not installed (optional adapter)")
	}
	run := func(args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, append([]string{"cli"}, args...)...)
		var out, errb bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errb
		if err := cmd.Run(); err != nil {
			return "", fmt.Errorf("adapt: codebase-memory-mcp %s: %w: %s", args[0], err, strings.TrimSpace(errb.String()))
		}
		return out.String(), nil
	}
	list, err := run("list_projects")
	if err != nil {
		return "", err
	}
	var parsed struct {
		Projects []struct {
			Name          string `json:"name"`
			RootPath      string `json:"root_path"`
			CanonicalRoot string `json:"canonical_root"`
		} `json:"projects"`
	}
	if err := json.Unmarshal([]byte(list), &parsed); err != nil {
		return "", fmt.Errorf("adapt: parse list_projects: %w", err)
	}
	project := ""
	real, _ := filepath.EvalSymlinks(root)
	for _, p := range parsed.Projects {
		if p.RootPath == root || p.RootPath == real || p.CanonicalRoot == real {
			project = p.Name
		}
	}
	if project == "" {
		return "", fmt.Errorf("adapt: %s is not indexed in codebase-memory-mcp", root)
	}
	out, err := run("trace_path", "--project", project, "--function-name", function, "--direction", "inbound")
	if err != nil {
		return "", err
	}
	if len(out) > 6000 {
		out = out[:6000] + "\n...[truncated]"
	}
	return "CBM_CALLERS project=" + project + " fn=" + function + "\n" + out, nil
}
