// Package pack builds a token-budgeted context bundle for one agent role.
package pack

import (
	"fmt"
	"sort"
	"strings"

	"github.com/JMSolorzano-13/alucidmem/internal/index"
	"github.com/JMSolorzano-13/alucidmem/internal/rec"
	"github.com/JMSolorzano-13/alucidmem/internal/store"
)

// roleTypes lists, per role, the record types it may receive, in priority order.
var roleTypes = map[string][]string{
	"planner":     {"rule", "guardrail", "glossary", "feature", "adr", "reference", "skill"},
	"architect":   {"architecture", "adr", "rule", "guardrail", "quality_profile", "feature", "function_rule", "stack", "skill", "reference"},
	"implementer": {"guardrail", "quality_profile", "rule", "function_rule", "feature", "stack", "skill"},
	"review":      {"guardrail", "quality_profile", "rule", "function_rule", "skill"},
	"tester":      {"guardrail", "rule", "feature", "function_rule", "stack", "skill"},
	"sentinel":    {"adr", "architecture", "log", "rule"},
}

// alwaysInclude lists types pulled in without a query match (hard limits).
var alwaysInclude = map[string][]string{
	"architect":   {"guardrail", "quality_profile"},
	"implementer": {"guardrail", "quality_profile"},
	"review":      {"guardrail", "quality_profile"},
	"planner":     {"guardrail"},
	"tester":      {"guardrail"},
	"sentinel":    {},
}

// Roles returns the supported role names.
func Roles() []string {
	out := make([]string, 0, len(roleTypes))
	for r := range roleTypes {
		out = append(out, r)
	}
	sort.Strings(out)
	return out
}

// Options configures a pack.
type Options struct {
	Role   string
	Epic   string
	Query  string
	Budget int
}

// Result is a built pack.
type Result struct {
	Text    string
	Used    int
	Budget  int
	Dropped int
	Items   []string
}

// Build assembles the pack. Order: active epic state, always-on hard rules,
// query matches, then recent records of the role's types, until budget is hit.
func Build(st *store.Store, db *index.DB, o Options) (*Result, error) {
	types, ok := roleTypes[o.Role]
	if !ok {
		return nil, fmt.Errorf("pack: unknown role %q (use %s)", o.Role, strings.Join(Roles(), ","))
	}
	if o.Budget <= 0 {
		o.Budget = 1500
	}
	if o.Budget > 20000 {
		o.Budget = 20000
	}
	if _, _, err := db.Sync(); err != nil {
		return nil, err
	}
	res := &Result{Budget: o.Budget}
	var b strings.Builder
	line := func(s string) {
		b.WriteString(s)
		b.WriteString("\n")
		res.Used += rec.EstimateTokens(s) + 1
	}
	line(fmt.Sprintf("PACK role=%s project=%s budget=%d", o.Role, st.Cfg.Project, o.Budget))

	epics, err := st.ListEpics()
	if err != nil {
		return nil, err
	}
	for _, e := range epics {
		if e.Status != "active" || (o.Epic != "" && e.Epic != o.Epic) {
			continue
		}
		line(fmt.Sprintf("EPIC %s status=%s role=%s spec=%s updated=%s", e.Epic, e.Status, e.Role, e.Spec, e.Updated))
		if e.Inv != "" {
			line("  inv: " + e.Inv)
		}
		if sz := e.Sizing(); sz != "" {
			line("  sizing: " + sz)
		}
		for _, kv := range [][2]string{{"task", e.Task}, {"step", e.Step}, {"next", e.Next}} {
			if kv[1] != "" {
				line("  " + kv[0] + ": " + kv[1])
			}
		}
		for _, x := range e.Blockers {
			line("  blocker: " + x)
		}
		for _, x := range e.Decisions {
			line("  decision: " + x)
		}
		if len(e.Files) > 0 {
			line("  files: " + strings.Join(e.Files, " "))
		}
	}

	perRec := o.Budget / 5
	if perRec < 120 {
		perRec = 120
	}
	included := map[string]bool{}
	const reserve = 24 // tokens kept for the END line
	limit := o.Budget - reserve
	add := func(h index.Hit) bool {
		if included[h.ID] {
			return true
		}
		r, err := st.Get(h.ID)
		if err != nil {
			return true
		}
		if r.Scope != "project" && o.Epic != "" && r.Scope != "epic:"+o.Epic {
			return true
		}
		if r.Scope != "project" && o.Epic == "" {
			return true
		}
		body := r.Body
		trunc := ""
		if r.Tokens > perRec {
			cut := perRec * 4
			if cut < len(body) {
				body = body[:cut]
				if i := strings.LastIndex(body, "\n"); i > cut/2 {
					body = body[:i]
				}
				trunc = fmt.Sprintf(" ...[+%d tok: get %s]", r.Tokens-rec.EstimateTokens(body), r.ID)
			}
		}
		flag := ""
		if r.Status == "stale" {
			flag = " STALE"
		}
		entry := fmt.Sprintf("[%s %s v=%s%s] %s\n%s%s", r.ID, r.Topic, r.LastVerified, flag, r.Type, strings.TrimSpace(body), trunc)
		cost := rec.EstimateTokens(entry) + 1
		if res.Used+cost > limit {
			res.Dropped++
			return false
		}
		line(entry)
		included[r.ID] = true
		res.Items = append(res.Items, r.ID)
		return true
	}

	for _, t := range alwaysInclude[o.Role] {
		hits, err := db.Recent([]string{t}, 50)
		if err != nil {
			return nil, err
		}
		for _, h := range hits {
			if !add(h) {
				break
			}
		}
	}
	if o.Query != "" {
		hits, err := db.Search(o.Query, types, 40)
		if err != nil {
			return nil, err
		}
		for _, h := range hits {
			if !add(h) {
				break
			}
		}
	}
	// Recent records give general context but cost tokens: cap them harder
	// when a query already selected the relevant ones.
	recentShare := 0.6
	if o.Query != "" {
		recentShare = 0.25
	}
	limit = res.Used + int(float64(o.Budget-res.Used)*recentShare)
	if limit > o.Budget-reserve {
		limit = o.Budget - reserve
	}
	rest, err := db.Recent(types, 60)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(rest, func(i, j int) bool { return typeRank(types, rest[i].Type) < typeRank(types, rest[j].Type) })
	for _, h := range rest {
		if !add(h) {
			break
		}
	}
	line(fmt.Sprintf("END used=%d budget=%d dropped=%d items=%d", res.Used, res.Budget, res.Dropped, len(res.Items)))
	res.Text = b.String()
	return res, nil
}

func typeRank(types []string, t string) int {
	for i, x := range types {
		if x == t {
			return i
		}
	}
	return len(types)
}
