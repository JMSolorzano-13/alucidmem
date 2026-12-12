package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/JMSolorzano-13/alucidmem/internal/rec"
	"github.com/JMSolorzano-13/alucidmem/internal/redact"
)

var epicRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,40}$`)

const (
	maxDecisions = 10
	maxFiles     = 20
	maxBlockers  = 5
)

// Epic sizing enums, validated on handoff.
var (
	SizeValues   = []string{"trivial", "normal", "major"}
	ImpactValues = []string{"poc", "mvp", "prod", "client-small", "client-large", "strategic"}
	LaneValues   = []string{"none", "seq", "parallel"}
	FTValues     = []string{"yes", "no"}
)

// MaxBudgetChars bounds the free-text epic budget.
const MaxBudgetChars = 60

// Sizing renders the sizing fields on one line ("" when none is set).
func (e *Epic) Sizing() string {
	var parts []string
	for _, kv := range [][2]string{{"size", e.Size}, {"impact", e.Impact}, {"lane", e.Lane}, {"ft", e.FT}} {
		if kv[1] != "" {
			parts = append(parts, kv[0]+"="+kv[1])
		}
	}
	if e.Budget != "" {
		parts = append(parts, fmt.Sprintf("budget=%q", e.Budget))
	}
	return strings.Join(parts, " ")
}

func checkEnum(field, v string, allowed []string) error {
	if v == "" || containsStr(allowed, v) {
		return nil
	}
	return fmt.Errorf("store: invalid %s %q (%s)", field, v, strings.Join(allowed, "|"))
}

// Epic is the active (RAM-like) memory of one concurrent epic.
type Epic struct {
	Epic      string
	Status    string // active | done | archived
	Role      string
	Task      string
	Step      string
	Next      string
	Spec      string
	Session   string
	Updated   string
	Inv       string // immutable invariants line
	Size      string // trivial | normal | major
	Impact    string // poc | mvp | prod | client-small | client-large | strategic
	Lane      string // none | seq | parallel
	Budget    string // free text, max 60 chars
	FT        string // yes | no
	Blockers  []string
	Decisions []string
	Files     []string
}

// HandoffInput carries the fields a role hand-off may change.
type HandoffInput struct {
	Epic       string
	Status     string
	Role       string
	Task       string
	Step       string
	Next       string
	Spec       string
	Session    string
	Inv        string
	Size       string
	Impact     string
	Lane       string
	Budget     string
	FT         string
	ForceInv   bool
	Decisions  []string
	Blockers   []string
	ClearBlock bool
	Files      []string
}

func (s *Store) epicPath(name string) string {
	return filepath.Join(s.Dir, "active", name+".md")
}

// ValidEpic reports whether name is a legal epic slug.
func ValidEpic(name string) bool { return epicRe.MatchString(name) }

// Format serializes an epic.
func (e *Epic) Format() string {
	var b strings.Builder
	b.WriteString("---\n")
	for _, kv := range [][2]string{{"epic", e.Epic}, {"status", e.Status}, {"role", e.Role}, {"task", e.Task},
		{"step", e.Step}, {"next", e.Next}, {"spec", e.Spec}, {"session", e.Session}, {"updated", e.Updated}, {"inv", e.Inv},
		{"size", e.Size}, {"impact", e.Impact}, {"lane", e.Lane}, {"budget", e.Budget}, {"ft", e.FT}} {
		if kv[1] != "" {
			b.WriteString(kv[0] + ": " + oneLine(kv[1]) + "\n")
		}
	}
	b.WriteString("---\n")
	for _, sec := range []struct {
		name  string
		items []string
	}{{"blockers", e.Blockers}, {"decisions", e.Decisions}, {"files", e.Files}} {
		b.WriteString("## " + sec.name + "\n")
		for _, it := range sec.items {
			b.WriteString("- " + oneLine(it) + "\n")
		}
	}
	return b.String()
}

func oneLine(s string) string {
	return strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(s))
}

// Tokens estimates the size of the serialized epic.
func (e *Epic) Tokens() int { return rec.EstimateTokens(e.Format()) }

func parseEpic(text string) (*Epic, error) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if !strings.HasPrefix(text, "---\n") {
		return nil, errors.New("store: epic missing front matter")
	}
	rest := text[4:]
	end := strings.Index(rest, "\n---\n")
	if end < 0 {
		return nil, errors.New("store: epic unterminated front matter")
	}
	e := &Epic{}
	for _, line := range strings.Split(rest[:end], "\n") {
		k, v, ok := strings.Cut(line, ": ")
		if !ok {
			continue
		}
		switch k {
		case "epic":
			e.Epic = v
		case "status":
			e.Status = v
		case "role":
			e.Role = v
		case "task":
			e.Task = v
		case "step":
			e.Step = v
		case "next":
			e.Next = v
		case "spec":
			e.Spec = v
		case "session":
			e.Session = v
		case "updated":
			e.Updated = v
		case "inv":
			e.Inv = v
		case "size":
			e.Size = v
		case "impact":
			e.Impact = v
		case "lane":
			e.Lane = v
		case "budget":
			e.Budget = v
		case "ft":
			e.FT = v
		}
	}
	var cur *[]string
	for _, line := range strings.Split(rest[end+5:], "\n") {
		switch {
		case strings.HasPrefix(line, "## blockers"):
			cur = &e.Blockers
		case strings.HasPrefix(line, "## decisions"):
			cur = &e.Decisions
		case strings.HasPrefix(line, "## files"):
			cur = &e.Files
		case strings.HasPrefix(line, "- ") && cur != nil:
			*cur = append(*cur, strings.TrimPrefix(line, "- "))
		}
	}
	return e, nil
}

// GetEpic loads one epic.
func (s *Store) GetEpic(name string) (*Epic, error) {
	if !ValidEpic(name) {
		return nil, fmt.Errorf("store: invalid epic slug %q", name)
	}
	data, err := os.ReadFile(s.epicPath(name))
	if err != nil {
		return nil, fmt.Errorf("store: epic %q: %w", name, err)
	}
	return parseEpic(string(data))
}

// ListEpics returns all epics sorted by name.
func (s *Store) ListEpics() ([]*Epic, error) {
	entries, err := os.ReadDir(filepath.Join(s.Dir, "active"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("store: list epics: %w", err)
	}
	var out []*Epic
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		ep, err := s.GetEpic(strings.TrimSuffix(e.Name(), ".md"))
		if err != nil {
			return nil, err
		}
		out = append(out, ep)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Epic < out[j].Epic })
	return out, nil
}

// Handoff applies a role hand-off to an epic, creating it when new.
// Enforces: concurrent epic cap, immutable invariants, secret rejection,
// and a hard token cap (oldest decisions and files are pruned first).
func (s *Store) Handoff(in HandoffInput) (*Epic, []string, error) {
	if !ValidEpic(in.Epic) {
		return nil, nil, fmt.Errorf("store: invalid epic slug %q (use a-z 0-9 _ -)", in.Epic)
	}
	for _, c := range []struct {
		f, v string
		ok   []string
	}{{"size", in.Size, SizeValues}, {"impact", in.Impact, ImpactValues}, {"lane", in.Lane, LaneValues}, {"ft", in.FT, FTValues}} {
		if err := checkEnum(c.f, c.v, c.ok); err != nil {
			return nil, nil, err
		}
	}
	if n := len([]rune(in.Budget)); n > MaxBudgetChars {
		return nil, nil, fmt.Errorf("store: budget is %d chars, max %d", n, MaxBudgetChars)
	}
	for _, v := range append(append([]string{in.Task, in.Step, in.Next, in.Inv, in.Budget}, in.Decisions...), in.Blockers...) {
		if f := redact.Scan(v); len(f) > 0 {
			return nil, nil, fmt.Errorf("store: secret detected in hand-off (%s)", f[0].Name)
		}
	}
	e, err := s.GetEpic(in.Epic)
	isNew := false
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return nil, nil, err
		}
		isNew = true
		e = &Epic{Epic: in.Epic, Status: "active"}
	}
	if isNew || (in.Status == "active" && e.Status != "active") {
		all, err := s.ListEpics()
		if err != nil {
			return nil, nil, err
		}
		n := 0
		for _, o := range all {
			if o.Status == "active" && o.Epic != in.Epic {
				n++
			}
		}
		if n >= s.Cfg.MaxEpics {
			return nil, nil, fmt.Errorf("store: %d active epics already (max_epics=%d): close one first", n, s.Cfg.MaxEpics)
		}
	}
	set := func(dst *string, v string) {
		if v != "" {
			*dst = v
		}
	}
	if in.Status != "" {
		if in.Status != "active" && in.Status != "done" && in.Status != "archived" {
			return nil, nil, fmt.Errorf("store: invalid epic status %q", in.Status)
		}
		e.Status = in.Status
	}
	set(&e.Role, in.Role)
	set(&e.Task, in.Task)
	set(&e.Step, in.Step)
	set(&e.Next, in.Next)
	set(&e.Spec, in.Spec)
	set(&e.Session, in.Session)
	set(&e.Size, in.Size)
	set(&e.Impact, in.Impact)
	set(&e.Lane, in.Lane)
	set(&e.Budget, oneLine(in.Budget))
	set(&e.FT, in.FT)
	if in.Inv != "" {
		if e.Inv != "" && e.Inv != in.Inv && !in.ForceInv {
			return nil, nil, errors.New("store: invariants are immutable once set (use force to override)")
		}
		e.Inv = in.Inv
	}
	if in.ClearBlock {
		e.Blockers = nil
	}
	e.Blockers = append(e.Blockers, in.Blockers...)
	today := rec.Today()
	for _, d := range in.Decisions {
		e.Decisions = append(e.Decisions, today+" "+d)
	}
	for _, f := range in.Files {
		if redact.ForbiddenPath(f) {
			return nil, nil, fmt.Errorf("store: forbidden path %q", f)
		}
		if !containsStr(e.Files, f) {
			e.Files = append(e.Files, f)
		}
	}
	e.Updated = today
	var pruned []string
	prune := func(list *[]string, max int, label string) {
		for len(*list) > max {
			pruned = append(pruned, label+": "+(*list)[0])
			*list = (*list)[1:]
		}
	}
	prune(&e.Decisions, maxDecisions, "decision")
	prune(&e.Files, maxFiles, "file")
	prune(&e.Blockers, maxBlockers, "blocker")
	for e.Tokens() > s.Cfg.ActiveCapTokens && len(e.Decisions) > 1 {
		pruned = append(pruned, "decision: "+e.Decisions[0])
		e.Decisions = e.Decisions[1:]
	}
	for e.Tokens() > s.Cfg.ActiveCapTokens && len(e.Files) > 1 {
		pruned = append(pruned, "file: "+e.Files[0])
		e.Files = e.Files[1:]
	}
	if e.Tokens() > s.Cfg.ActiveCapTokens {
		return nil, nil, fmt.Errorf("store: epic exceeds cap %d tokens even after pruning: shorten task/next/inv", s.Cfg.ActiveCapTokens)
	}
	if err := atomicWrite(s.epicPath(e.Epic), []byte(e.Format())); err != nil {
		return nil, nil, err
	}
	return e, pruned, nil
}

// ExpiredEpics returns active epics not updated within ActiveTTLDays.
func (s *Store) ExpiredEpics() ([]*Epic, error) {
	all, err := s.ListEpics()
	if err != nil {
		return nil, err
	}
	var out []*Epic
	for _, e := range all {
		if e.Status != "active" {
			continue
		}
		t, err := time.Parse(rec.DateLayout, e.Updated)
		if err != nil || rec.Now().Sub(t) > time.Duration(s.Cfg.ActiveTTLDays)*24*time.Hour {
			out = append(out, e)
		}
	}
	return out, nil
}

// EpicPath exposes the file path of an epic.
func (s *Store) EpicPath(name string) string { return s.epicPath(name) }

func containsStr(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
