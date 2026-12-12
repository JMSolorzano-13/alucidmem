// Package store persists context records and active epic memory as files.
package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/JMSolorzano-13/alucidmem/internal/rec"
	"github.com/JMSolorzano-13/alucidmem/internal/redact"
)

const DirName = ".alucidmem"
const SchemaVersion = 1

// MaxBodyBytes bounds one record; larger knowledge belongs in several records.
const MaxBodyBytes = 64 * 1024

// Config holds project-level limits, stored as `key: value` lines.
type Config struct {
	SchemaVersion    int
	Project          string
	MaxEpics         int
	ActiveCapTokens  int
	StaleDays        int
	ActiveTTLDays    int
	MaxGuardrails    int
	MaxSkills        int
	LogMaxLines      int
	ContextCapTokens int
	CommentTags      []string // header-tag prefixes for `code comments`
}

func defaultConfig(project string) Config {
	return Config{SchemaVersion: SchemaVersion, Project: project, MaxEpics: 4, ActiveCapTokens: 800,
		StaleDays: 90, ActiveTTLDays: 14, MaxGuardrails: 40, MaxSkills: 12, LogMaxLines: 200, ContextCapTokens: 60000,
		CommentTags: []string{"@sdd-", "@asdd-", "@human-debug"}}
}

// Store is a handle to one .alucidmem directory.
type Store struct {
	Dir  string // absolute path of .alucidmem
	Root string // project root (parent of Dir)
	Cfg  Config
}

// Find locates the store by walking up from start (or ALUCIDMEM_DIR).
func Find(start string) (*Store, error) {
	if env := os.Getenv("ALUCIDMEM_DIR"); env != "" {
		return open(env)
	}
	dir, err := filepath.Abs(start)
	if err != nil {
		return nil, fmt.Errorf("store: abs path: %w", err)
	}
	for {
		cand := filepath.Join(dir, DirName)
		if st, err := os.Stat(cand); err == nil && st.IsDir() {
			return open(cand)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil, errors.New("store: no .alucidmem found (run `alucidmem init`)")
		}
		dir = parent
	}
}

func open(dir string) (*Store, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("store: abs path: %w", err)
	}
	s := &Store{Dir: dir, Root: filepath.Dir(dir)}
	if err := s.loadConfig(); err != nil {
		return nil, err
	}
	return s, nil
}

// Init creates the layout. Safe to run twice.
func Init(root, project string) (*Store, error) {
	dir := filepath.Join(root, DirName)
	for _, sub := range []string{"active", "context", "archive", "index"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			return nil, fmt.Errorf("store: mkdir %s: %w", sub, err)
		}
	}
	for _, t := range rec.Types {
		if err := os.MkdirAll(filepath.Join(dir, "context", t), 0o755); err != nil {
			return nil, fmt.Errorf("store: mkdir type %s: %w", t, err)
		}
	}
	if err := writeIfMissing(filepath.Join(dir, ".gitignore"), "index/\n*.db\n*.db-wal\n*.db-shm\n"); err != nil {
		return nil, err
	}
	if project == "" {
		project = filepath.Base(root)
	}
	cfgPath := filepath.Join(dir, "config")
	if _, err := os.Stat(cfgPath); errors.Is(err, fs.ErrNotExist) {
		s := &Store{Dir: dir, Root: root, Cfg: defaultConfig(project)}
		if err := s.saveConfig(); err != nil {
			return nil, err
		}
	}
	return open(dir)
}

func writeIfMissing(path, content string) error {
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	return atomicWrite(path, []byte(content))
}

func atomicWrite(path string, data []byte) error {
	// Git does not track empty directories: recreate on every write.
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("store: mkdir %s: %w", filepath.Dir(path), err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return fmt.Errorf("store: temp file: %w", err)
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(name)
		return fmt.Errorf("store: write: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return fmt.Errorf("store: close: %w", err)
	}
	if err := os.Chmod(name, 0o644); err != nil {
		os.Remove(name)
		return fmt.Errorf("store: chmod: %w", err)
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return fmt.Errorf("store: rename: %w", err)
	}
	return nil
}

func (s *Store) cfgPath() string { return filepath.Join(s.Dir, "config") }

func (s *Store) saveConfig() error {
	c := s.Cfg
	lines := []string{
		"schema_version: " + strconv.Itoa(c.SchemaVersion),
		"project: " + c.Project,
		"max_epics: " + strconv.Itoa(c.MaxEpics),
		"active_cap_tokens: " + strconv.Itoa(c.ActiveCapTokens),
		"stale_days: " + strconv.Itoa(c.StaleDays),
		"active_ttl_days: " + strconv.Itoa(c.ActiveTTLDays),
		"max_guardrails: " + strconv.Itoa(c.MaxGuardrails),
		"max_skills: " + strconv.Itoa(c.MaxSkills),
		"log_max_lines: " + strconv.Itoa(c.LogMaxLines),
		"context_cap_tokens: " + strconv.Itoa(c.ContextCapTokens),
		"comment_tags: " + strings.Join(c.CommentTags, ","),
	}
	return atomicWrite(s.cfgPath(), []byte(strings.Join(lines, "\n")+"\n"))
}

func (s *Store) loadConfig() error {
	data, err := os.ReadFile(s.cfgPath())
	if err != nil {
		return fmt.Errorf("store: read config: %w", err)
	}
	c := defaultConfig(filepath.Base(s.Root))
	c.SchemaVersion = 0
	for _, line := range strings.Split(string(data), "\n") {
		k, v, ok := strings.Cut(line, ": ")
		if !ok {
			continue
		}
		n, _ := strconv.Atoi(v)
		switch k {
		case "schema_version":
			c.SchemaVersion = n
		case "project":
			c.Project = v
		case "max_epics":
			c.MaxEpics = n
		case "active_cap_tokens":
			c.ActiveCapTokens = n
		case "stale_days":
			c.StaleDays = n
		case "active_ttl_days":
			c.ActiveTTLDays = n
		case "max_guardrails":
			c.MaxGuardrails = n
		case "max_skills":
			c.MaxSkills = n
		case "comment_tags":
			var tags []string
			for _, t := range strings.Split(v, ",") {
				if t = strings.TrimSpace(t); t != "" {
					tags = append(tags, t)
				}
			}
			if len(tags) > 0 {
				c.CommentTags = tags
			}
		case "log_max_lines":
			c.LogMaxLines = n
		case "context_cap_tokens":
			c.ContextCapTokens = n
		}
	}
	if c.SchemaVersion == 0 {
		return errors.New("store: config missing schema_version")
	}
	if c.SchemaVersion > SchemaVersion {
		return fmt.Errorf("store: schema %d is newer than this binary (%d): upgrade alucidmem", c.SchemaVersion, SchemaVersion)
	}
	s.Cfg = c
	return nil
}

// Migrate upgrades the on-disk schema in place. v1 is the first version, so it
// only stamps the current version; later versions add steps here.
func (s *Store) Migrate() (from, to int, err error) {
	from = s.Cfg.SchemaVersion
	to = SchemaVersion
	if from == to {
		return from, to, nil
	}
	s.Cfg.SchemaVersion = to
	return from, to, s.saveConfig()
}

// ContextDir returns the directory of one record type.
func (s *Store) ContextDir(t string) string { return filepath.Join(s.Dir, "context", t) }

// IndexPath is the derived SQLite cache path.
func (s *Store) IndexPath() string { return filepath.Join(s.Dir, "index", "index.db") }

// SaveOpts controls Save behavior.
type SaveOpts struct {
	Redact bool // replace secrets instead of rejecting
}

// Save validates, redacts and writes a record. If Topic+Type+Scope matches an
// existing record, that record is updated in place (stable topic upsert).
func (s *Store) Save(r *rec.Record, o SaveOpts) (*rec.Record, error) {
	if len(r.Body) > MaxBodyBytes {
		return nil, fmt.Errorf("store: body is %d bytes, max %d: split it or summarize", len(r.Body), MaxBodyBytes)
	}
	if r.Status == "" {
		r.Status = "active"
	}
	if r.Scope == "" {
		r.Scope = "project"
	}
	today := rec.Today()
	if r.LastVerified == "" {
		r.LastVerified = today
	}
	if f := redact.Scan(r.Body + "\n" + r.Topic); len(f) > 0 {
		if !o.Redact {
			return nil, fmt.Errorf("store: secret detected (%s, line %d): rerun with redaction or remove it", f[0].Name, f[0].Line)
		}
		r.Body = redact.Redact(r.Body)
	}
	for _, p := range []string{r.Source, strings.SplitN(r.Anchor, "#", 2)[0]} {
		if p != "" && redact.ForbiddenPath(p) {
			return nil, fmt.Errorf("store: forbidden path %q", p)
		}
	}
	existing, err := s.FindByTopic(r.Type, r.Topic, r.Scope)
	if err != nil {
		return nil, err
	}
	if existing != nil && r.ID == "" {
		r.ID = existing.ID
		r.Created = existing.Created
		r.Path = existing.Path
	}
	if r.ID == "" {
		id, err := rec.NewID(r.Type)
		if err != nil {
			return nil, err
		}
		r.ID = id
	}
	if r.Created == "" {
		r.Created = today
	}
	if err := r.Validate(); err != nil {
		return nil, err
	}
	if r.Type == "guardrail" {
		n, err := s.countActive("guardrail", r.ID)
		if err != nil {
			return nil, err
		}
		if n >= s.Cfg.MaxGuardrails {
			return nil, fmt.Errorf("store: guardrail limit %d reached: prune before adding", s.Cfg.MaxGuardrails)
		}
	}
	if r.Type == "skill" && r.Status == "active" {
		n, err := s.countActive("skill", r.ID)
		if err != nil {
			return nil, err
		}
		if n >= s.Cfg.MaxSkills {
			return nil, fmt.Errorf("store: skill limit %d reached (max_skills): update an existing skill topic or retire one first", s.Cfg.MaxSkills)
		}
	}
	path := filepath.Join(s.ContextDir(r.Type), r.ID+".md")
	if err := atomicWrite(path, []byte(r.Format())); err != nil {
		return nil, err
	}
	r.Path = path
	if r.Supersedes != "" && r.Supersedes != r.ID {
		if old, err := s.Get(r.Supersedes); err == nil && old.Status != "superseded" {
			old.Status = "superseded"
			if err := s.Write(old); err != nil {
				return nil, err
			}
		}
	}
	return r, nil
}

func (s *Store) countActive(typ, exceptID string) (int, error) {
	all, err := s.List(typ)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, r := range all {
		if r.Status == "active" && r.ID != exceptID {
			n++
		}
	}
	return n, nil
}

// Load reads one record file.
func (s *Store) Load(path string) (*rec.Record, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("store: read %s: %w", path, err)
	}
	r, err := rec.Parse(string(data))
	if err != nil {
		return nil, fmt.Errorf("store: parse %s: %w", path, err)
	}
	r.Path = path
	return r, nil
}

// List returns all records of a type (all types when typ is empty), sorted by id.
func (s *Store) List(typ string) ([]*rec.Record, error) {
	types := rec.Types
	if typ != "" {
		if !rec.ValidType(typ) {
			return nil, fmt.Errorf("store: invalid type %q", typ)
		}
		types = []string{typ}
	}
	var out []*rec.Record
	for _, t := range types {
		entries, err := os.ReadDir(s.ContextDir(t))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("store: list %s: %w", t, err)
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			r, err := s.Load(filepath.Join(s.ContextDir(t), e.Name()))
			if err != nil {
				return nil, err
			}
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// FindByTopic returns the live (non-archived) record with this topic key.
func (s *Store) FindByTopic(typ, topic, scope string) (*rec.Record, error) {
	all, err := s.List(typ)
	if err != nil {
		return nil, err
	}
	for _, r := range all {
		if r.Topic == topic && r.Scope == scope && r.Status != "superseded" && r.Status != "archived" {
			return r, nil
		}
	}
	return nil, nil
}

// Get resolves an id or topic key (first match) to a record.
func (s *Store) Get(key string) (*rec.Record, error) {
	if !strings.ContainsAny(key, `/\`) {
		for _, t := range rec.Types {
			p := filepath.Join(s.ContextDir(t), key+".md")
			if _, err := os.Stat(p); err == nil {
				return s.Load(p)
			}
		}
	}
	all, err := s.List("")
	if err != nil {
		return nil, err
	}
	var byTopic *rec.Record
	for _, r := range all {
		if r.ID == key {
			return r, nil
		}
		if byTopic == nil && r.Topic == key && r.Status != "archived" && r.Status != "superseded" {
			byTopic = r
		}
	}
	if byTopic != nil {
		return byTopic, nil
	}
	return nil, fmt.Errorf("store: record %q not found", key)
}

// Write persists an already-loaded record in place (used by hygiene and touch).
func (s *Store) Write(r *rec.Record) error {
	if r.Path == "" {
		return errors.New("store: record has no path")
	}
	if err := r.Validate(); err != nil {
		return err
	}
	return atomicWrite(r.Path, []byte(r.Format()))
}

// Archive moves a file under archive/ without deleting it.
func (s *Store) Archive(path string) (string, error) {
	rel, err := filepath.Rel(s.Dir, path)
	if err != nil {
		return "", fmt.Errorf("store: rel path: %w", err)
	}
	dst := filepath.Join(s.Dir, "archive", rec.Today(), strings.ReplaceAll(rel, string(filepath.Separator), "__"))
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", fmt.Errorf("store: mkdir archive: %w", err)
	}
	if err := os.Rename(path, dst); err != nil {
		return "", fmt.Errorf("store: archive %s: %w", path, err)
	}
	return dst, nil
}

// AtomicWrite exposes the atomic writer to sibling packages.
func AtomicWrite(path string, data []byte) error { return atomicWrite(path, data) }
