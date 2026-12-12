package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/JMSolorzano-13/alucidmem/internal/pack"
)

// evalTask is one pre-declared rubric item. The rubric is written before the
// run so results cannot be tuned after the fact.
type evalTask struct {
	ID             string   `json:"id"`
	Role           string   `json:"role"`
	Epic           string   `json:"epic"`
	Query          string   `json:"query"`
	Budget         int      `json:"budget"`
	MustInclude    []string `json:"must_include"`
	MustNotInclude []string `json:"must_not_include"`
	MaxTokens      int      `json:"max_tokens"`
	BaselineTokens int      `json:"baseline_tokens"` // tokens the old sdd-skill resume load needs
}

type evalFile struct {
	Name       string     `json:"name"`
	ProjectDir string     `json:"project_dir"`
	Tasks      []evalTask `json:"tasks"`
}

// Score weights (total 10): coverage 7, budget 2, noise 1.
func score(t evalTask, text string, used int) (float64, int, int) {
	hit := 0
	lower := strings.ToLower(text)
	for _, m := range t.MustInclude {
		if strings.Contains(lower, strings.ToLower(m)) {
			hit++
		}
	}
	cov := 7.0
	if len(t.MustInclude) > 0 {
		cov = 7.0 * float64(hit) / float64(len(t.MustInclude))
	}
	b := 0.0
	if t.MaxTokens == 0 || used <= t.MaxTokens {
		b = 2
	}
	n := 1.0
	for _, m := range t.MustNotInclude {
		if strings.Contains(text, m) { // case-sensitive: "STALE" is a marker, "stale" is a word
			n = 0
		}
	}
	return cov + b + n, hit, len(t.MustInclude)
}

func evalCmd(c *common, args []string, e env) (int, error) {
	if err := c.parse(args); err != nil {
		return 2, err
	}
	if len(c.pos) != 2 || c.pos[0] != "run" {
		return 2, errors.New("usage: eval run TASKS.json [--dir PROJECT]")
	}
	data, err := os.ReadFile(c.pos[1])
	if err != nil {
		return 1, fmt.Errorf("read tasks: %w", err)
	}
	var ef evalFile
	if err := json.Unmarshal(data, &ef); err != nil {
		return 1, fmt.Errorf("parse tasks: %w", err)
	}
	dir := *c.dir
	if dir == "." && ef.ProjectDir != "" {
		dir = ef.ProjectDir
	}
	*c.dir = dir
	a, err := c.open()
	if err != nil {
		return 1, err
	}
	defer a.Close()
	fmt.Fprintf(e.out, "EVAL %s project=%s tasks=%d\n", ef.Name, a.St.Cfg.Project, len(ef.Tasks))
	sum, tokNew, tokOld, tokNewB := 0.0, 0, 0, 0
	for _, t := range ef.Tasks {
		if t.Budget == 0 {
			t.Budget = 1500
		}
		res, err := pack.Build(a.St, a.DB, pack.Options{Role: t.Role, Epic: t.Epic, Query: t.Query, Budget: t.Budget})
		if err != nil {
			return 1, fmt.Errorf("task %s: %w", t.ID, err)
		}
		sc, hit, need := score(t, res.Text, res.Used)
		sum += sc
		tokNew += res.Used
		if t.BaselineTokens > 0 {
			tokOld += t.BaselineTokens
			tokNewB += res.Used
		}
		fmt.Fprintf(e.out, "  %s role=%s score=%.1f/10 coverage=%d/%d tokens=%d baseline=%d\n", t.ID, t.Role, sc, hit, need, res.Used, t.BaselineTokens)
	}
	mean := 0.0
	if len(ef.Tasks) > 0 {
		mean = sum / float64(len(ef.Tasks))
	}
	fmt.Fprintf(e.out, "MEAN score=%.2f tokens_all_tasks=%d\n", mean, tokNew)
	if tokOld > 0 {
		fmt.Fprintf(e.out, "RESUME tokens_alucidmem=%d tokens_baseline=%d ratio=%.2f\n", tokNewB, tokOld, float64(tokNewB)/float64(tokOld))
	}
	return 0, nil
}
