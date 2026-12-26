package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// mcp remove, like skills remove, deletes only what its plan showed.
func TestMcpRemoveKeepsAServerChangedAfterThePlan(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	write := func(rel, body string) string {
		p := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	claude := write(".claude.json", `{"mcpServers":{"s":{"command":"old"}}}`)
	grok := write(".grok/config.toml", "[mcp_servers.s]\ncommand = \"old\"\n")
	plan, err := PlanRemoveMcp(ScopeUser, home, "s", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	write(".claude.json", `{"mcpServers":{"s":{"command":"mine now"}}}`)
	_, err = ApplyManagePlan(plan, nil)
	if err == nil || !strings.Contains(err.Error(), "changed after the plan") {
		t.Fatalf("err = %v", err)
	}
	if got, _ := os.ReadFile(claude); !strings.Contains(string(got), "mine now") {
		t.Fatalf("the edited server is gone: %s", got)
	}
	if got, _ := os.ReadFile(grok); strings.Contains(string(got), "old") {
		t.Fatalf("the unchanged server is still there: %s", got)
	}
}
