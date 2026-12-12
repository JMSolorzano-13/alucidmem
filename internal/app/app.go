// Package app is the service layer shared by the CLI and the MCP server.
// Every operation returns text already formatted for agents ("agent") or
// humans ("human").
package app

import (
	"fmt"
	"sort"
	"strings"

	"github.com/JMSolorzano-13/alucidmem/internal/code"
	"github.com/JMSolorzano-13/alucidmem/internal/hygiene"
	"github.com/JMSolorzano-13/alucidmem/internal/index"
	"github.com/JMSolorzano-13/alucidmem/internal/pack"
	"github.com/JMSolorzano-13/alucidmem/internal/rec"
	"github.com/JMSolorzano-13/alucidmem/internal/store"
)

// App bundles the store and its derived index.
type App struct {
	St     *store.Store
	DB     *index.DB
	Format string // agent | human
}

// New opens the index for a store.
func New(st *store.Store, format string) (*App, error) {
	db, err := index.Open(st)
	if err != nil {
		return nil, err
	}
	if format == "" {
		format = "agent"
	}
	if format != "agent" && format != "human" {
		db.Close()
		return nil, fmt.Errorf("app: unknown format %q (agent|human)", format)
	}
	return &App{St: st, DB: db, Format: format}, nil
}

// Close releases the index.
func (a *App) Close() error { return a.DB.Close() }

func (a *App) human() bool { return a.Format == "human" }

// SaveParams are the inputs of Save.
type SaveParams struct {
	Type, Topic, Owner, Scope, Source, Anchor, Supersedes, Status, Body string
	Redact                                                              bool
}

// Save writes or updates a context record.
func (a *App) Save(p SaveParams) (string, error) {
	r := &rec.Record{Type: p.Type, Topic: p.Topic, Owner: p.Owner, Scope: p.Scope, Source: p.Source,
		Anchor: p.Anchor, Supersedes: p.Supersedes, Status: p.Status, Body: p.Body}
	if p.Anchor != "" {
		if _, err := code.Index(a.DB.SQL, a.St.Root); err != nil {
			return "", err
		}
		h, ok, err := code.ResolveAnchor(a.DB.SQL, p.Anchor)
		if err != nil {
			return "", err
		}
		if !ok {
			return "", fmt.Errorf("app: anchor %q not found in code index (check path#symbol)", p.Anchor)
		}
		r.AnchorHash = h
	}
	saved, err := a.St.Save(r, store.SaveOpts{Redact: p.Redact})
	if err != nil {
		return "", err
	}
	if a.human() {
		return fmt.Sprintf("The record is saved.\nThe id is %s.\nThe type is %s. The topic is %s.\nThe size is %d tokens.\n", saved.ID, saved.Type, saved.Topic, saved.Tokens), nil
	}
	out := fmt.Sprintf("SAVED id=%s type=%s topic=%s status=%s tok=%d", saved.ID, saved.Type, saved.Topic, saved.Status, saved.Tokens)
	if saved.AnchorHash != "" {
		out += " anchor=" + saved.Anchor + " hash=" + saved.AnchorHash
	}
	return out + "\n", nil
}

// Get returns one record by id or topic key.
func (a *App) Get(key string) (string, error) {
	r, err := a.St.Get(key)
	if err != nil {
		return "", err
	}
	state := ""
	if r.Anchor != "" {
		s, err := code.CheckAnchor(a.DB.SQL, r.Anchor, r.AnchorHash)
		if err != nil {
			return "", err
		}
		state = string(s)
	}
	if a.human() {
		var b strings.Builder
		fmt.Fprintf(&b, "Record %s.\nType: %s. Topic: %s. Status: %s.\nOwner: %s. Last verified: %s.\n", r.ID, r.Type, r.Topic, r.Status, r.Owner, r.LastVerified)
		if state != "" {
			fmt.Fprintf(&b, "The code anchor %s is in state %s.\n", r.Anchor, state)
		}
		b.WriteString("\n" + r.Body + "\n")
		return b.String(), nil
	}
	head := fmt.Sprintf("REC id=%s type=%s topic=%s status=%s scope=%s owner=%s v=%s tok=%d", r.ID, r.Type, r.Topic, r.Status, r.Scope, r.Owner, r.LastVerified, r.Tokens)
	if r.Anchor != "" {
		head += " anchor=" + r.Anchor + " anchor_state=" + state
	}
	return head + "\n" + r.Body + "\n", nil
}

// Touch re-verifies a record: refreshes date, anchor hash and status.
func (a *App) Touch(key string) (string, error) {
	r, err := a.St.Get(key)
	if err != nil {
		return "", err
	}
	if r.Anchor != "" {
		if _, err := code.Index(a.DB.SQL, a.St.Root); err != nil {
			return "", err
		}
		h, ok, err := code.ResolveAnchor(a.DB.SQL, r.Anchor)
		if err != nil {
			return "", err
		}
		if !ok {
			return "", fmt.Errorf("app: anchor %q no longer resolves: update the anchor or supersede the record", r.Anchor)
		}
		r.AnchorHash = h
	}
	r.LastVerified = rec.Today()
	if r.Status == "stale" {
		r.Status = "active"
	}
	if err := a.St.Write(r); err != nil {
		return "", err
	}
	return fmt.Sprintf("TOUCHED id=%s v=%s status=%s\n", r.ID, r.LastVerified, r.Status), nil
}

// Search runs ranked FTS over records.
func (a *App) Search(query string, types []string, limit int) (string, error) {
	if _, _, err := a.DB.Sync(); err != nil {
		return "", err
	}
	hits, err := a.DB.Search(query, types, limit)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	if a.human() {
		fmt.Fprintf(&b, "Found %d records.\n", len(hits))
		for _, h := range hits {
			fmt.Fprintf(&b, "- %s (%s, %s): %s\n", h.ID, h.Type, h.Topic, h.Snippet)
		}
		return b.String(), nil
	}
	fmt.Fprintf(&b, "HITS n=%d\n", len(hits))
	for _, h := range hits {
		flag := ""
		if h.Status == "stale" {
			flag = " STALE"
		}
		fmt.Fprintf(&b, "%s %s %s tok=%d%s | %s\n", h.ID, h.Type, h.Topic, h.Tokens, flag, h.Snippet)
	}
	return b.String(), nil
}

// Pack builds a role bundle.
func (a *App) Pack(role, epic, query string, budget int) (string, error) {
	res, err := pack.Build(a.St, a.DB, pack.Options{Role: role, Epic: epic, Query: query, Budget: budget})
	if err != nil {
		return "", err
	}
	return res.Text, nil
}

// Handoff updates an epic.
func (a *App) Handoff(in store.HandoffInput) (string, error) {
	e, pruned, err := a.St.Handoff(in)
	if err != nil {
		return "", err
	}
	if a.human() {
		return fmt.Sprintf("The epic %s is updated.\nThe status is %s. The role is %s.\nThe next step is: %s.\nThe size is %d of %d tokens.\n", e.Epic, e.Status, e.Role, e.Next, e.Tokens(), a.St.Cfg.ActiveCapTokens), nil
	}
	out := fmt.Sprintf("HANDOFF epic=%s status=%s role=%s tok=%d/%d pruned=%d\n", e.Epic, e.Status, e.Role, e.Tokens(), a.St.Cfg.ActiveCapTokens, len(pruned))
	for _, p := range pruned {
		out += "  pruned " + p + "\n"
	}
	return out, nil
}

// Epics lists epics.
func (a *App) Epics() (string, error) {
	es, err := a.St.ListEpics()
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, e := range es {
		if a.human() {
			fmt.Fprintf(&b, "Epic %s is %s. Role: %s. Task: %s. Next: %s.\n", e.Epic, e.Status, e.Role, e.Task, e.Next)
		} else {
			fmt.Fprintf(&b, "EPIC %s status=%s role=%s task=%q next=%q updated=%s tok=%d\n", e.Epic, e.Status, e.Role, e.Task, e.Next, e.Updated, e.Tokens())
		}
	}
	if len(es) == 0 {
		return "no epics\n", nil
	}
	return b.String(), nil
}

// Status summarizes the memory.
func (a *App) Status() (string, error) {
	if _, _, err := a.DB.Sync(); err != nil {
		return "", err
	}
	counts, err := a.DB.Counts()
	if err != nil {
		return "", err
	}
	es, err := a.St.ListEpics()
	if err != nil {
		return "", err
	}
	langs, err := code.Languages(a.DB.SQL)
	if err != nil {
		return "", err
	}
	total, active := 0, 0
	keys := make([]string, 0, len(counts))
	for k, n := range counts {
		total += n
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, e := range es {
		if e.Status == "active" {
			active++
		}
	}
	var b strings.Builder
	if a.human() {
		fmt.Fprintf(&b, "The project is %s.\nThe memory has %d records.\n%d of %d epics are active.\n", a.St.Cfg.Project, total, active, a.St.Cfg.MaxEpics)
		for _, e := range es {
			fmt.Fprintf(&b, "Epic %s is %s. The next step is: %s.\n", e.Epic, e.Status, e.Next)
		}
		b.WriteString("\n```mermaid\nflowchart LR\n  P[Project] --> R[Records " + fmt.Sprint(total) + "]\n")
		for i, e := range es {
			fmt.Fprintf(&b, "  P --> E%d[Epic %s %s]\n", i, e.Epic, e.Status)
		}
		b.WriteString("```\n")
		return b.String(), nil
	}
	fmt.Fprintf(&b, "STATUS project=%s schema=%d records=%d epics=%d/%d\n", a.St.Cfg.Project, a.St.Cfg.SchemaVersion, total, active, a.St.Cfg.MaxEpics)
	for _, k := range keys {
		fmt.Fprintf(&b, "  %s=%d\n", k, counts[k])
	}
	for _, e := range es {
		fmt.Fprintf(&b, "  EPIC %s status=%s role=%s next=%q\n", e.Epic, e.Status, e.Role, e.Next)
	}
	if len(langs) > 0 {
		var parts []string
		for _, l := range code.SortedKeys(langs) {
			parts = append(parts, fmt.Sprintf("%s=%d", l, langs[l]))
		}
		fmt.Fprintf(&b, "  code files: %s\n", strings.Join(parts, " "))
	}
	return b.String(), nil
}

// Timeline lists recent activity (records and epics), newest first.
func (a *App) Timeline(limit int) (string, error) {
	if limit <= 0 {
		limit = 15
	}
	type ev struct{ date, line string }
	var evs []ev
	all, err := a.St.List("")
	if err != nil {
		return "", err
	}
	for _, r := range all {
		evs = append(evs, ev{r.LastVerified, fmt.Sprintf("%s rec %s %s %s", r.LastVerified, r.ID, r.Topic, r.Status)})
	}
	es, err := a.St.ListEpics()
	if err != nil {
		return "", err
	}
	for _, e := range es {
		evs = append(evs, ev{e.Updated, fmt.Sprintf("%s epic %s %s next=%q", e.Updated, e.Epic, e.Status, e.Next)})
	}
	sort.SliceStable(evs, func(i, j int) bool { return evs[i].date > evs[j].date })
	var b strings.Builder
	for i, e := range evs {
		if i >= limit {
			break
		}
		b.WriteString(e.line + "\n")
	}
	return b.String(), nil
}

// CodeIndex refreshes the symbol index and reports coverage.
func (a *App) CodeIndex() (string, error) {
	cov, err := code.Index(a.DB.SQL, a.St.Root)
	if err != nil {
		return "", err
	}
	var langs []string
	for _, l := range code.SortedKeys(cov.ByLang) {
		langs = append(langs, fmt.Sprintf("%s=%d", l, cov.ByLang[l]))
	}
	if a.human() {
		return fmt.Sprintf("The code index is ready.\nIt has %d symbols from %d files.\n%d files are new or changed. %d files are unchanged.\n%d large files are skipped.\n", cov.Symbols, cov.FilesSeen, cov.Parsed, cov.Unchanged, cov.SkippedLarge), nil
	}
	out := fmt.Sprintf("CODE_INDEX files=%d parsed=%d unchanged=%d removed=%d skipped_large=%d skipped_secret=%d symbols=%d langs=[%s] errors=%d\n",
		cov.FilesSeen, cov.Parsed, cov.Unchanged, cov.Removed, cov.SkippedLarge, cov.SkippedSecret, cov.Symbols, strings.Join(langs, " "), len(cov.Errors))
	for i, e := range cov.Errors {
		if i >= 5 {
			break
		}
		out += "  err " + e + "\n"
	}
	return out, nil
}

func symLine(s code.Symbol) string {
	return fmt.Sprintf("%s#%s %s L%d-%d h=%s conf=%s | %s", s.Path, s.QName, s.Kind, s.Start, s.End, s.Hash, s.Conf, s.Sig)
}

// CodeOutline lists the symbols of a file.
func (a *App) CodeOutline(path string) (string, error) {
	if _, err := code.Index(a.DB.SQL, a.St.Root); err != nil {
		return "", err
	}
	syms, err := code.Outline(a.DB.SQL, strings.TrimPrefix(path, "./"))
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "OUTLINE %s n=%d\n", path, len(syms))
	for _, s := range syms {
		b.WriteString("  " + symLine(s) + "\n")
	}
	return b.String(), nil
}

// CodeFind searches symbols by name.
func (a *App) CodeFind(pattern string, limit int) (string, error) {
	if _, err := code.Index(a.DB.SQL, a.St.Root); err != nil {
		return "", err
	}
	syms, err := code.Find(a.DB.SQL, pattern, limit)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "FIND %q n=%d\n", pattern, len(syms))
	for _, s := range syms {
		b.WriteString("  " + symLine(s) + "\n")
	}
	return b.String(), nil
}

// Verify checks memory health (read-only).
func (a *App) Verify() (string, int, error) {
	if _, err := code.Index(a.DB.SQL, a.St.Root); err != nil {
		return "", 0, err
	}
	issues, err := hygiene.Verify(a.St, a.DB)
	if err != nil {
		return "", 0, err
	}
	errs := 0
	for _, i := range issues {
		if i.Severity == "error" {
			errs++
		}
	}
	var b strings.Builder
	if a.human() {
		if len(issues) == 0 {
			return "The memory is healthy. No issue found.\n", 0, nil
		}
		fmt.Fprintf(&b, "The check found %d issues. %d are errors.\n", len(issues), errs)
		for _, i := range issues {
			fmt.Fprintf(&b, "- %s: %s. %s.\n", strings.ToUpper(i.Severity), i.Target, i.Msg)
		}
		return b.String(), errs, nil
	}
	fmt.Fprintf(&b, "VERIFY issues=%d errors=%d\n", len(issues), errs)
	for _, i := range issues {
		fmt.Fprintf(&b, "  %s %s %s: %s\n", i.Severity, i.Code, i.Target, i.Msg)
	}
	return b.String(), errs, nil
}

// GC plans or applies cleanup.
func (a *App) GC(apply bool) (string, error) {
	if _, err := code.Index(a.DB.SQL, a.St.Root); err != nil {
		return "", err
	}
	acts, err := hygiene.GC(a.St, a.DB, apply)
	if err != nil {
		return "", err
	}
	mode := "DRY-RUN"
	if apply {
		mode = "APPLIED"
	}
	var b strings.Builder
	if a.human() {
		verb := "would do"
		if apply {
			verb = "did"
		}
		fmt.Fprintf(&b, "The cleanup %s %d actions.\n", verb, len(acts))
		for _, x := range acts {
			fmt.Fprintf(&b, "- %s on %s: %s.\n", x.Kind, x.Target, x.Detail)
		}
		if !apply && len(acts) > 0 {
			b.WriteString("Nothing changed. Use --apply to run the actions.\n")
		}
		return b.String(), nil
	}
	fmt.Fprintf(&b, "GC %s actions=%d\n", mode, len(acts))
	for _, x := range acts {
		fmt.Fprintf(&b, "  %s %s: %s\n", x.Kind, x.Target, x.Detail)
	}
	return b.String(), nil
}

// Rebuild drops and rebuilds the derived cache.
func (a *App) Rebuild() (string, error) {
	if err := a.DB.Reset(); err != nil {
		return "", err
	}
	changed, _, err := a.DB.Sync()
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("REBUILT records=%d\n", changed), nil
}
