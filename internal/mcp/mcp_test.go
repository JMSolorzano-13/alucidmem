package mcp

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/JMSolorzano-13/alucidmem/internal/app"
	"github.com/JMSolorzano-13/alucidmem/internal/store"
)

func run(t *testing.T, profile string, lines ...string) []map[string]any {
	t.Helper()
	st, err := store.Init(t.TempDir(), "t")
	if err != nil {
		t.Fatal(err)
	}
	a, err := app.New(st, "agent")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	var out bytes.Buffer
	if err := Serve(a, profile, "test", strings.NewReader(strings.Join(lines, "\n")+"\n"), &out); err != nil {
		t.Fatal(err)
	}
	var res []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if l == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("stdout must be only JSON lines, got %q", l)
		}
		res = append(res, m)
	}
	return res
}

func TestInitializeToolsListAndCall(t *testing.T) {
	res := run(t, "full",
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"mem_save","arguments":{"type":"rule","topic":"a","body":"hello world","owner":"architect"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"mem_search","arguments":{"query":"hello"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"mem_save","arguments":{"type":"rule","topic":"b"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"nope"}`,
	)
	if len(res) != 6 {
		t.Fatalf("notification must not get a reply; got %d replies", len(res))
	}
	init := res[0]["result"].(map[string]any)
	if init["protocolVersion"] != "2025-11-25" {
		t.Fatalf("must echo supported version: %v", init)
	}
	tl := res[1]["result"].(map[string]any)["tools"].([]any)
	if len(tl) != 11 {
		t.Fatalf("full profile must expose 11 tools, got %d", len(tl))
	}
	save := res[2]["result"].(map[string]any)
	if save["isError"] != false || !strings.Contains(save["content"].([]any)[0].(map[string]any)["text"].(string), "SAVED") {
		t.Fatalf("save failed: %v", save)
	}
	search := res[3]["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(search, "HITS n=1") {
		t.Fatalf("search: %s", search)
	}
	bad := res[4]["result"].(map[string]any)
	if bad["isError"] != true {
		t.Fatalf("missing body must return isError: %v", bad)
	}
	if res[5]["error"].(map[string]any)["code"].(float64) != -32601 {
		t.Fatalf("unknown method must be -32601: %v", res[5])
	}
}

func TestReadProfileHidesWriteTools(t *testing.T) {
	res := run(t, "read",
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"mem_save","arguments":{}}}`,
	)
	tl := res[0]["result"].(map[string]any)["tools"].([]any)
	for _, x := range tl {
		name := x.(map[string]any)["name"].(string)
		if name == "mem_save" || name == "mem_handoff" || name == "mem_verify" {
			t.Fatalf("read profile leaked %s", name)
		}
	}
	if res[1]["error"] == nil {
		t.Fatal("calling a hidden tool must fail")
	}
}

func TestStatelessCallWithoutInitialize(t *testing.T) {
	res := run(t, "work", `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"mem_status","arguments":{}}}`)
	if res[0]["result"] == nil {
		t.Fatalf("must work without initialize: %v", res[0])
	}
}

func TestToolDescriptionsStayShort(t *testing.T) {
	total := 0
	for _, tl := range tools() {
		b, _ := json.Marshal(tl)
		total += len(b)
		if len(tl.Description) > 110 {
			t.Fatalf("description too long for %s", tl.Name)
		}
	}
	if total > 6000 {
		t.Fatalf("tool schemas cost too many tokens: %d bytes", total)
	}
	t.Logf("tool schema bytes=%d (~%d tokens)", total, total/4)
}

func TestReadProfileHasRefsAndCallersAndHandoffSizing(t *testing.T) {
	res := run(t, "read", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	names := map[string]bool{}
	for _, x := range res[0]["result"].(map[string]any)["tools"].([]any) {
		names[x.(map[string]any)["name"].(string)] = true
	}
	for _, n := range []string{"code_refs", "code_callers"} {
		if !names[n] {
			t.Fatalf("read profile must expose %s: %v", n, names)
		}
	}
	res = run(t, "work",
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"mem_handoff","arguments":{"epic":"e1","size":"major","impact":"prod","lane":"seq","budget":"rounds=3","ft":"yes"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"mem_handoff","arguments":{"epic":"e1","size":"bogus"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"code_callers","arguments":{"name":"nothing"}}}`)
	if res[0]["result"].(map[string]any)["isError"] != false || res[1]["result"].(map[string]any)["isError"] != true {
		t.Fatalf("handoff sizing validation over MCP: %v", res)
	}
	if res[2]["error"] != nil || res[2]["result"].(map[string]any)["isError"] != false {
		t.Fatalf("work profile must include code_callers: %v", res[2])
	}
}
