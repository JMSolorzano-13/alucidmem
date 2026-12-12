// Package adapt connects alucidmem with existing artifacts: import from an
// sdd-skill folder and export to portable formats. None of these is required
// to use alucidmem.
package adapt

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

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

// Plan kinds: record and epic are written on apply; skipped and hint are
// report-only lines (source material that was not imported, and sibling
// sources such as .gamedev/ that this importer does not read).
const (
	KindRecord  = "record"
	KindEpic    = "epic"
	KindSkipped = "skipped"
	KindHint    = "hint"
)

type mapping struct {
	file    string
	typ     string
	topic   string
	owner   string
	tail    bool // keep only the last LogMaxLines lines
	split   bool // one record per `## ` section (better retrieval units)
	adrKeys bool // section key = ADR id found in the heading (only for the ADR file)
}

// Canonical topics match what asdd-skill expects: stack/main, arch/overview.
var sddMap = []mapping{
	{"context_ai.md", "architecture", "arch/overview", "architect", false, false, false},
	{"docs/constitution.md", "rule", "constitution", "architect", false, true, false},
	{"baseline/TECH_STACK.md", "stack", "stack/main", "architect", false, false, false},
	{"baseline/ARCHITECTURE_ADR.md", "adr", "adr", "architect", false, true, true},
	{"baseline/TECH_DEBT.md", "log", "tech_debt", "planner", true, false, false},
	{"baseline/DEV_LOG.md", "log", "dev_log", "implementer", true, false, false},
	{"history/decisions.log", "log", "decisions_log", "planner", true, false, false},
	{"docs/agents.md", "reference", "sdd_agents", "architect", false, false, false},
}

const sddSourcePrefix = ".sdd-skill/"

const maxBodyChars = 12000

var slugBad = regexp.MustCompile(`[^a-z0-9_-]+`)

func slug(s string) string {
	s = strings.Trim(slugBad.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if len(s) > 40 {
		s = strings.Trim(s[:40], "-")
	}
	return s
}

type chunk struct {
	key, body string
	truncated bool
}

var adrRe = regexp.MustCompile(`(?i)\bADR-\d+\b`)

// splitSections cuts a document at `## ` headings. With adrKeys the chunk key
// is the ADR id when the heading has one; otherwise (and for every other
// document, such as the constitution) it is a slug of the heading.
func splitSections(text string, adrKeys bool) []chunk {
	var out []chunk
	var cur []string
	key := ""
	flush := func() {
		body := strings.TrimSpace(strings.Join(cur, "\n"))
		if key != "" && body != "" {
			cut := false
			if len(body) > 3000 {
				body = body[:3000] + "\n...[truncated on import]"
				cut = true
			}
			out = append(out, chunk{key, body, cut})
		}
		cur = nil
	}
	seen := map[string]int{}
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(line, "## ") {
			flush()
			h := strings.TrimSpace(strings.TrimPrefix(line, "## "))
			if m := adrRe.FindString(h); m != "" && adrKeys {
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

// capBody applies the tail and size caps and reports what was dropped.
func capBody(s string, tail bool, maxLines int) (string, string) {
	note := ""
	if tail {
		lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
		if len(lines) > maxLines {
			note = fmt.Sprintf("tail kept %d of %d lines", maxLines, len(lines))
			lines = lines[len(lines)-maxLines:]
		}
		s = strings.Join(lines, "\n")
	}
	if len(s) > maxBodyChars {
		if note != "" {
			note += "; "
		}
		note += fmt.Sprintf("truncated %d to %d chars", len(s), maxBodyChars)
		s = s[:maxBodyChars] + "\n...[truncated on import]"
	}
	return s, note
}

// ImportSDD reads an .sdd-skill folder and creates records and one epic.
// It never modifies the source. With apply=false it only reports the plan.
// The plan also lists source files that were not imported (KindSkipped) and
// sibling sources this importer does not read (KindHint).
//
// A record whose topic already exists and did not come from .sdd-skill/ (for
// example one written by an agent) is never overwritten.
func ImportSDD(st *store.Store, sddDir string, apply bool) ([]Planned, error) {
	if info, err := os.Stat(sddDir); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("adapt: %q is not a directory", sddDir)
	}
	var plan []Planned
	consumed := map[string]bool{}
	emit := func(m mapping, body, src, extra string) error {
		body = strings.TrimSpace(body)
		if body == "" {
			return nil
		}
		body, capNote := capBody(body, m.tail, st.Cfg.LogMaxLines)
		cleaned := redact.Redact(body)
		notes := []string{}
		for _, n := range []string{extra, capNote} {
			if n != "" {
				notes = append(notes, n)
			}
		}
		if cleaned != body {
			notes = append(notes, "secrets redacted")
		}
		if old, err := st.FindByTopic(m.typ, m.topic, "project"); err != nil {
			return err
		} else if old != nil && !strings.HasPrefix(old.Source, sddSourcePrefix) {
			plan = append(plan, Planned{Kind: KindSkipped, Type: m.typ, Topic: m.topic, Source: src, Note: "kept existing record (not from .sdd-skill)"})
			return nil
		}
		plan = append(plan, Planned{Kind: KindRecord, Type: m.typ, Topic: m.topic, Source: src, Tokens: rec.EstimateTokens(cleaned), Note: strings.Join(notes, "; ")})
		if !apply {
			return nil
		}
		_, err := st.Save(&rec.Record{Type: m.typ, Topic: m.topic, Owner: m.owner, Source: sddSourcePrefix + src, Body: cleaned}, store.SaveOpts{Redact: true})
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
		consumed[m.file] = true
		if m.split {
			chunks := splitSections(string(data), m.adrKeys)
			if len(chunks) >= 2 {
				for _, c := range chunks {
					mm := m
					mm.topic = m.topic + "/" + c.key
					extra := ""
					if c.truncated {
						extra = "section truncated to 3000 chars"
					}
					if err := emit(mm, c.body, m.file, extra); err != nil {
						return nil, err
					}
				}
				continue
			}
		}
		if err := emit(m, string(data), m.file, ""); err != nil {
			return nil, err
		}
	}
	// One feature record per spec: spec.md as spec/<id>, or bug.md as bug/<id>
	// when the folder is a bug record without a spec.
	dirs, _ := filepath.Glob(filepath.Join(sddDir, "specs", "*"))
	sort.Strings(dirs)
	for _, d := range dirs {
		if info, err := os.Stat(d); err != nil || !info.IsDir() {
			continue
		}
		id := filepath.Base(d)
		file, topic := "spec.md", "spec/"+id
		if _, err := os.Stat(filepath.Join(d, file)); err != nil {
			file, topic = "bug.md", "bug/"+id
		}
		path := filepath.Join(d, file)
		data, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("adapt: read %s: %w", path, err)
		}
		lines := strings.Split(string(data), "\n")
		extra := ""
		if len(lines) > 60 {
			extra = fmt.Sprintf("first 60 of %d lines", len(lines))
			lines = lines[:60]
		}
		rel, _ := filepath.Rel(sddDir, path)
		rel = filepath.ToSlash(rel)
		consumed[rel] = true
		if err := emit(mapping{typ: "feature", topic: topic, owner: "planner"}, strings.Join(lines, "\n"), rel, extra); err != nil {
			return nil, err
		}
	}
	if data, err := os.ReadFile(filepath.Join(sddDir, "state.md")); err == nil {
		consumed["state.md"] = true
		in, p := epicFromState(string(data))
		plan = append(plan, p)
		if apply {
			if _, _, err := st.Handoff(in); err != nil {
				return nil, err
			}
		}
	}
	plan = append(plan, skippedFiles(sddDir, consumed)...)
	plan = append(plan, siblingHints(sddDir)...)
	return plan, nil
}

// skippedFiles groups source files that no mapping read (prompts, human
// summaries, plan/tasks/checklist, other logs) into one line per group.
func skippedFiles(sddDir string, consumed map[string]bool) []Planned {
	groups := map[string]int{}
	_ = filepath.WalkDir(sddDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() == ".DS_Store" {
			return nil
		}
		rel, _ := filepath.Rel(sddDir, path)
		rel = filepath.ToSlash(rel)
		if consumed[rel] {
			return nil
		}
		parts := strings.Split(rel, "/")
		switch {
		case parts[0] == "specs" && len(parts) == 3:
			groups["specs/*/"+parts[2]]++
		case len(parts) > 1:
			groups[parts[0]+"/*"]++
		default:
			groups[rel]++
		}
		return nil
	})
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]Planned, 0, len(keys))
	for _, k := range keys {
		out = append(out, Planned{Kind: KindSkipped, Topic: k, Note: fmt.Sprintf("%d file(s) not imported", groups[k])})
	}
	return out
}

// siblingHints reports other spec-driven folders next to .sdd-skill/ whose
// content this importer does not read and which may be newer.
func siblingHints(sddDir string) []Planned {
	parent := filepath.Dir(filepath.Clean(sddDir))
	var out []Planned
	for _, name := range []string{".gamedev", ".grill"} {
		if info, err := os.Stat(filepath.Join(parent, name)); err == nil && info.IsDir() {
			out = append(out, Planned{Kind: KindHint, Topic: name, Note: "present, not imported by import sdd; may hold newer state"})
		}
	}
	return out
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
	return in, Planned{Kind: KindEpic, Topic: name, Source: "state.md", Note: "status=" + status}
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
