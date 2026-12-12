package adapt

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestEpicFromStateDialects(t *testing.T) {
	cases := []struct {
		name, text, epic, role, next, status string
	}{
		{"kv-lines", "inv: gates never skipped\n## Current Cycle\ncurrent_role: @implementer\ncurrent_task: \"bug-002: fix\"\nnext_role: @tester\nspec_active: bug-002-w5k-payment-receipt-getattr\nstatus: AWAITING_DEPLOY\n",
			"bug-002-w5k-payment-receipt-getattr", "implementer", "tester", "active"},
		{"one-line pairs", "inv: x\nrole=@review task=\"Audit code for Task #1\" next=@tester spec=bug-001-m4c-sync-stuck attempts=0 status=IN_REVIEW\nnotes: spec-015 CLOSED\n",
			"bug-001-m4c-sync-stuck", "review", "tester", "active"},
		{"spanish", "# SDD State\n**Spec activa:** bug-010-p2w-partner-vat-anchor\n**Rol actual:** @review\n**Tarea actual:** REVIEW: tasks 1 y 2\n**Próximo rol:** @tester si approve\nstatus: in_review\n",
			"bug-010-p2w-partner-vat-anchor", "review", "tester si approve", "active"},
		{"closed", "current_role: @planner\nspec_active: spec-001-x7k\nstatus: COMPLETED\nnext_role: none\n", "spec-001-x7k", "planner", "", "done"},
	}
	for _, c := range cases {
		in, _ := epicFromState(c.text)
		if in.Epic != c.epic || in.Role != c.role || in.Next != c.next || in.Status != c.status {
			t.Errorf("%s: got epic=%q role=%q next=%q status=%q", c.name, in.Epic, in.Role, in.Next, in.Status)
		}
	}
}

func TestCBMBridgeOptional(t *testing.T) {
	if _, err := exec.LookPath("codebase-memory-mcp"); err != nil {
		if _, e := CBMCallers(t.TempDir(), "x"); e == nil {
			t.Fatal("must error clearly when the optional tool is absent")
		}
		t.Skip("codebase-memory-mcp not installed")
	}
	root := os.Getenv("ALUCIDMEM_TEST_CBM_ROOT")
	if root == "" {
		t.Skip("set ALUCIDMEM_TEST_CBM_ROOT to an indexed project and ALUCIDMEM_TEST_CBM_FN to a function")
	}
	out, err := CBMCallers(root, os.Getenv("ALUCIDMEM_TEST_CBM_FN"))
	if err != nil || !strings.Contains(out, "callers") {
		t.Fatalf("bridge failed: %v\n%s", err, out)
	}
	t.Log(out)
}
