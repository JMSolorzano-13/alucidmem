// Package rec defines the context record model and its on-disk text format.
package rec

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Now is replaceable in tests.
var Now = time.Now

const DateLayout = "2006-01-02"

// Types lists the allowed context record types.
var Types = []string{
	"rule", "guardrail", "adr", "architecture", "feature", "function_rule",
	"log", "stack", "reference", "glossary", "skill", "quality_profile",
}

var Statuses = []string{"active", "stale", "superseded", "archived"}

var scopeRe = regexp.MustCompile(`^(project|epic:[a-z0-9][a-z0-9_-]{0,40}|session:[A-Za-z0-9_-]{1,40})$`)

// Record is one context memory item.
type Record struct {
	ID           string
	Type         string
	Topic        string
	Owner        string
	Status       string
	Created      string
	LastVerified string
	Source       string
	Supersedes   string
	Scope        string
	Anchor       string
	AnchorHash   string
	Tokens       int
	Body         string
	Path         string // set on load; never serialized
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// ValidType reports whether t is an allowed record type.
func ValidType(t string) bool { return contains(Types, t) }

// ValidStatus reports whether s is an allowed status.
func ValidStatus(s string) bool { return contains(Statuses, s) }

// EstimateTokens approximates tokens as bytes/4, rounded up.
func EstimateTokens(s string) int { return (len(s) + 3) / 4 }

// Today returns the current date as YYYY-MM-DD.
func Today() string { return Now().Format(DateLayout) }

// NewID builds a collision-safe id: <type>-<yyyymmdd>-<6 hex>.
func NewID(typ string) (string, error) {
	var b [3]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("rec: random id: %w", err)
	}
	return strings.ReplaceAll(typ, "_", "-") + "-" + Now().Format("20060102") + "-" + hex.EncodeToString(b[:]), nil
}

// Validate checks required fields and formats.
func (r *Record) Validate() error {
	if !ValidType(r.Type) {
		return fmt.Errorf("rec: invalid type %q", r.Type)
	}
	if strings.TrimSpace(r.Topic) == "" {
		return errors.New("rec: topic_key required")
	}
	if strings.ContainsAny(r.Topic, "\n\r") {
		return errors.New("rec: topic_key must be one line")
	}
	if strings.TrimSpace(r.Owner) == "" {
		return errors.New("rec: owner required (no owner, no save)")
	}
	if !ValidStatus(r.Status) {
		return fmt.Errorf("rec: invalid status %q", r.Status)
	}
	if !scopeRe.MatchString(r.Scope) {
		return fmt.Errorf("rec: invalid scope %q", r.Scope)
	}
	for _, d := range []string{r.Created, r.LastVerified} {
		if _, err := time.Parse(DateLayout, d); err != nil {
			return fmt.Errorf("rec: invalid date %q", d)
		}
	}
	for _, v := range []string{r.Owner, r.Source, r.Supersedes, r.Anchor, r.AnchorHash} {
		if strings.ContainsAny(v, "\n\r") {
			return errors.New("rec: header values must be one line")
		}
	}
	return nil
}

// Format serializes the record. Header order is fixed for stable diffs.
func (r *Record) Format() string {
	r.Tokens = EstimateTokens(r.Body) + EstimateTokens(r.Topic)
	var b strings.Builder
	b.WriteString("---\n")
	kv := func(k, v string) {
		if v != "" {
			b.WriteString(k + ": " + v + "\n")
		}
	}
	kv("id", r.ID)
	kv("type", r.Type)
	kv("topic_key", r.Topic)
	kv("owner", r.Owner)
	kv("status", r.Status)
	kv("scope", r.Scope)
	kv("created", r.Created)
	kv("last_verified", r.LastVerified)
	kv("source", r.Source)
	kv("supersedes", r.Supersedes)
	kv("anchor", r.Anchor)
	kv("anchor_hash", r.AnchorHash)
	kv("tokens", strconv.Itoa(r.Tokens))
	b.WriteString("---\n")
	b.WriteString(strings.TrimRight(r.Body, "\n"))
	b.WriteString("\n")
	return b.String()
}

// Parse reads a record from text.
func Parse(text string) (*Record, error) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if !strings.HasPrefix(text, "---\n") {
		return nil, errors.New("rec: missing front matter")
	}
	rest := text[4:]
	end := strings.Index(rest, "\n---\n")
	var head, body string
	if end >= 0 {
		head, body = rest[:end], rest[end+5:]
	} else if strings.HasSuffix(rest, "\n---") {
		head = rest[:len(rest)-4]
	} else {
		return nil, errors.New("rec: unterminated front matter")
	}
	r := &Record{Body: strings.TrimRight(body, "\n")}
	for _, line := range strings.Split(head, "\n") {
		k, v, ok := strings.Cut(line, ": ")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch k {
		case "id":
			r.ID = v
		case "type":
			r.Type = v
		case "topic_key":
			r.Topic = v
		case "owner":
			r.Owner = v
		case "status":
			r.Status = v
		case "scope":
			r.Scope = v
		case "created":
			r.Created = v
		case "last_verified":
			r.LastVerified = v
		case "source":
			r.Source = v
		case "supersedes":
			r.Supersedes = v
		case "anchor":
			r.Anchor = v
		case "anchor_hash":
			r.AnchorHash = v
		case "tokens":
			r.Tokens, _ = strconv.Atoi(v)
		}
	}
	if r.Tokens == 0 {
		r.Tokens = EstimateTokens(r.Body) + EstimateTokens(r.Topic)
	}
	return r, nil
}
