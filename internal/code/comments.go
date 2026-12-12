package code

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/JMSolorzano-13/alucidmem/internal/redact"
)

// DefaultCommentTags are the header-tag prefixes `code comments` looks for.
var DefaultCommentTags = []string{"@sdd-", "@asdd-", "@human-debug"}

// CommentLine is one source line carrying a header tag inside a comment.
type CommentLine struct {
	Line   int
	Text   string
	Tokens int
}

// FileComments groups the tagged lines of one file.
type FileComments struct {
	Path   string
	Lines  []CommentLine
	Tokens int
}

// CommentReport is the result of scanning for header-tag comments.
type CommentReport struct {
	Tags    []string
	Scanned int // code files read
	Files   []FileComments
	Lines   int
	Tokens  int
}

var commentLeaders = []string{"///", "//!", "//", "#", "/*", "*", "--", "<!--", `"""`, "'''"}

// tagged reports whether the line holds one of the tags right after a comment leader.
func tagged(line string, tags []string) bool {
	for _, t := range tags {
		for from := 0; ; {
			i := strings.Index(line[from:], t)
			if i < 0 {
				break
			}
			i += from
			head := strings.TrimRight(line[:i], " \t")
			for _, l := range commentLeaders {
				if strings.HasSuffix(head, l) {
					return true
				}
			}
			from = i + len(t)
		}
	}
	return false
}

// Comments lists comment lines carrying one of the tags, per file, with a
// token estimate (bytes/4) so skills can measure the comment overhead. paths
// are relative to root (files or folders); empty means the whole project.
func Comments(root string, paths, tags []string) (*CommentReport, error) {
	if len(tags) == 0 {
		tags = DefaultCommentTags
	}
	rep := &CommentReport{Tags: tags}
	if len(paths) == 0 {
		paths = []string{"."}
	}
	seen := map[string]bool{}
	scan := func(abs, rel string) error {
		if seen[rel] || LangOf(rel) == "" || redact.ForbiddenPath(rel) {
			return nil
		}
		seen[rel] = true
		info, err := os.Stat(abs)
		if err != nil || info.Size() > maxFileBytes {
			return nil
		}
		data, err := os.ReadFile(abs)
		if err != nil {
			return fmt.Errorf("code: read %s: %w", rel, err)
		}
		rep.Scanned++
		fc := FileComments{Path: rel}
		for i, l := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
			if !tagged(l, tags) {
				continue
			}
			t := strings.TrimSpace(l)
			n := (len(t) + 3) / 4
			fc.Lines = append(fc.Lines, CommentLine{Line: i + 1, Text: t, Tokens: n})
			fc.Tokens += n
		}
		if len(fc.Lines) > 0 {
			rep.Files = append(rep.Files, fc)
			rep.Lines += len(fc.Lines)
			rep.Tokens += fc.Tokens
		}
		return nil
	}
	for _, p := range paths {
		abs := p
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(root, p)
		}
		abs = filepath.Clean(abs)
		rel, err := filepath.Rel(root, abs)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("code: path %q is outside the project", p)
		}
		info, err := os.Stat(abs)
		if err != nil {
			return nil, fmt.Errorf("code: %w", err)
		}
		if !info.IsDir() {
			if err := scan(abs, filepath.ToSlash(rel)); err != nil {
				return nil, err
			}
			continue
		}
		err = filepath.WalkDir(abs, func(q string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if q != abs && (skipDirs[d.Name()] || strings.HasPrefix(d.Name(), ".")) {
					return filepath.SkipDir
				}
				return nil
			}
			r, rerr := filepath.Rel(root, q)
			if rerr != nil {
				return nil
			}
			return scan(q, filepath.ToSlash(r))
		})
		if err != nil {
			return nil, err
		}
	}
	return rep, nil
}
