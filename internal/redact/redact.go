// Package redact detects secrets in text and blocks forbidden paths.
package redact

import (
	"path/filepath"
	"regexp"
	"strings"
)

type pattern struct {
	name string
	re   *regexp.Regexp
}

var patterns = []pattern{
	{"aws_access_key", regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)},
	{"private_key", regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?(-----END [A-Z ]*PRIVATE KEY-----|$)`)},
	{"jwt", regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`)},
	{"bearer", regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]{20,}`)},
	{"github_token", regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{30,}\b`)},
	{"slack_token", regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`)},
	{"stripe_key", regexp.MustCompile(`\b[sr]k_(live|test)_[A-Za-z0-9]{16,}\b`)},
	{"assigned_secret", regexp.MustCompile(`(?i)\b(password|passwd|secret|api[_-]?key|token|access[_-]?key)\b\s*[:=]\s*["']?[^\s"'<>{}$]{8,}`)},
	{"url_credentials", regexp.MustCompile(`\b[a-z][a-z0-9+.-]*://[^\s:/@]+:[^\s:/@]{3,}@`)},
}

// Finding is one detected secret.
type Finding struct {
	Name string
	Line int
}

// Scan returns all secret findings in text.
func Scan(text string) []Finding {
	var out []Finding
	for _, p := range patterns {
		for _, loc := range p.re.FindAllStringIndex(text, -1) {
			out = append(out, Finding{Name: p.name, Line: 1 + strings.Count(text[:loc[0]], "\n")})
		}
	}
	return out
}

// Redact replaces every secret match with [REDACTED:<name>].
func Redact(text string) string {
	for _, p := range patterns {
		name := p.name
		text = p.re.ReplaceAllStringFunc(text, func(m string) string {
			if name == "assigned_secret" {
				if i := strings.IndexAny(m, ":="); i >= 0 {
					return m[:i+1] + " [REDACTED:" + name + "]"
				}
			}
			return "[REDACTED:" + name + "]"
		})
	}
	return text
}

var forbiddenNames = map[string]bool{
	".env": true, ".npmrc": true, ".pypirc": true, ".netrc": true, "id_rsa": true,
	"id_ed25519": true, "credentials": true, "credentials.json": true, "secrets.json": true,
	"service-account.json": true, ".pgpass": true,
}

var forbiddenExt = map[string]bool{".pem": true, ".key": true, ".p12": true, ".pfx": true, ".keystore": true}

var forbiddenDirs = map[string]bool{".ssh": true, ".aws": true, ".gnupg": true, ".kube": true}

// ForbiddenPath reports whether a path points at credential material that
// must never be read into memory, anchored, or imported.
func ForbiddenPath(p string) bool {
	clean := filepath.ToSlash(filepath.Clean(p))
	base := strings.ToLower(filepath.Base(clean))
	if forbiddenNames[base] || strings.HasPrefix(base, ".env.") || forbiddenExt[filepath.Ext(base)] {
		return true
	}
	for _, part := range strings.Split(clean, "/") {
		if forbiddenDirs[part] {
			return true
		}
	}
	return false
}
