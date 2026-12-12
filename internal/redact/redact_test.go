package redact

import (
	"strings"
	"testing"
)

func TestScanDetects(t *testing.T) {
	cases := map[string]string{
		"aws":    "key AKIAABCDEFGHIJKLMNOP here",
		"jwt":    "t eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abcdefghijk",
		"bearer": "Authorization: Bearer abcdefghijklmnopqrstuvwxyz0123",
		"pass":   "password = hunter2hunter2",
		"url":    "postgres://user:s3cretpw@host/db",
		"priv":   "-----BEGIN RSA PRIVATE KEY-----\nMIIB\n-----END RSA PRIVATE KEY-----",
		"github": "ghp_abcdefghijklmnopqrstuvwxyz0123456789",
		"stripe": "sk_live_abcdefghijklmnop1234",
	}
	for name, text := range cases {
		if len(Scan(text)) == 0 {
			t.Errorf("%s: secret not detected", name)
		}
		if strings.Contains(Redact(text), "REDACTED") == false {
			t.Errorf("%s: not redacted: %q", name, Redact(text))
		}
	}
}

func TestScanIgnoresNormalText(t *testing.T) {
	for _, s := range []string{
		"The token budget is 1500.", "use JWT expiry of 15m", "password hashing uses argon2",
		"api_key rotation policy documented", "see https://example.com/docs", "git@github.com:org/repo.git",
	} {
		if f := Scan(s); len(f) != 0 {
			t.Errorf("false positive on %q: %v", s, f)
		}
	}
}

func TestForbiddenPath(t *testing.T) {
	bad := []string{".env", "a/.env.local", "x/id_rsa", "k.pem", "home/.ssh/config", ".aws/credentials", "svc/credentials.json"}
	good := []string{"src/env.go", "docs/environment.md", "a/keys.go", "main.py"}
	for _, p := range bad {
		if !ForbiddenPath(p) {
			t.Errorf("%s must be forbidden", p)
		}
	}
	for _, p := range good {
		if ForbiddenPath(p) {
			t.Errorf("%s must be allowed", p)
		}
	}
}
