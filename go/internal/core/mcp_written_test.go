package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mcpNames(t *testing.T, path string, agent AgentKind) string {
	t.Helper()
	_, servers, _, err := readMcpTable(path, agent)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(sortedKeys(servers), ",")
}

func addEcho(t *testing.T, home, name string, agents ...AgentKind) {
	t.Helper()
	cmd := "/bin/echo " + name
	norm, err := McpFromCLI("stdio", &cmd, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := AddMcp(ScopeUser, home, name, norm, agents, false); err != nil {
		t.Fatal(err)
	}
}

// provider clear removed every MCP server of the agent, the user's too.
func TestClearProviderKeepsMcpServersSyncaDidNotAdd(t *testing.T) {
	for _, tc := range []struct {
		agent AgentKind
		path  string
		seed  string
	}{
		{AgentClaude, ".claude.json", `{"theme":"dark","mcpServers":{"mine":{"command":"mine"},"taken":{"command":"my-own"}}}`},
		{AgentOpenCode, ".config/opencode/opencode.json", `{"theme":"dark","mcp":{"mine":{"type":"local","command":["mine"]},"taken":{"type":"local","command":["my-own"]}}}`},
		{AgentGrok, ".grok/config.toml", "theme = \"dark\"\n[mcp_servers.mine]\ncommand = \"mine\"\n[mcp_servers.taken]\ncommand = \"my-own\"\n"},
	} {
		t.Run(tc.agent.String(), func(t *testing.T) {
			home := realTempHome(t)
			path := filepath.Join(home, tc.path)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(tc.seed), 0o644); err != nil {
				t.Fatal(err)
			}
			addEcho(t, home, "added", tc.agent)
			// The user's entry, overwritten by synca, stays theirs.
			addEcho(t, home, "taken", tc.agent)

			preview, err := ClearProvider(ScopeUser, home, tc.agent.String(), true, false)
			if err != nil {
				t.Fatal(err)
			}
			if !logHas(preview, `would remove mcp server "added"`) || !logHas(preview, `kept: mcp server "mine"`) ||
				!logHas(preview, "no record of adding it") || !logHas(preview, "--all-mcp") {
				t.Fatalf("preview %v", preview)
			}
			if got := mcpNames(t, path, tc.agent); got != "added,mine,taken" {
				t.Fatalf("dry run changed the config: %s", got)
			}

			if _, err := ClearProvider(ScopeUser, home, tc.agent.String(), false, false); err != nil {
				t.Fatal(err)
			}
			if got := mcpNames(t, path, tc.agent); got != "mine,taken" {
				t.Fatalf("after clear: %s", got)
			}
			if data, _ := os.ReadFile(path); !strings.Contains(string(data), "dark") {
				t.Fatalf("settings lost: %s", data)
			}

			log, err := ClearProvider(ScopeUser, home, tc.agent.String(), false, true)
			if err != nil {
				t.Fatal(err)
			}
			if got := mcpNames(t, path, tc.agent); got != "" {
				t.Fatalf("--all-mcp left %s: %v", got, log)
			}
		})
	}
}

func TestClearProviderKeepsChangedAndReaddedMcpServers(t *testing.T) {
	home := realTempHome(t)
	path := filepath.Join(home, ".claude.json")
	edit := func(body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	clear := func() []string {
		t.Helper()
		log, err := ClearProvider(ScopeUser, home, "claude", false, false)
		if err != nil {
			t.Fatal(err)
		}
		return log
	}

	addEcho(t, home, "s", AgentClaude)
	edit(`{"mcpServers":{"s":{"command":"/bin/echo","args":["s"],"type":"stdio","autoApprove":["x"]}}}`)
	if log := clear(); !logHas(log, "changed after synca wrote it") || mcpNames(t, path, AgentClaude) != "s" {
		t.Fatalf("edited entry: %v", log)
	}
	// Writing over a changed entry does not make it synca's again.
	addEcho(t, home, "s", AgentClaude)
	if clear(); mcpNames(t, path, AgentClaude) != "s" {
		t.Fatal("removed an entry the user had changed")
	}

	// mcp remove forgets the record, so a server the user adds later is theirs.
	edit(`{}`)
	addEcho(t, home, "s", AgentClaude)
	ours, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := RemoveMcp(ScopeUser, home, "s", nil, false, false); err != nil {
		t.Fatal(err)
	}
	edit(string(ours))
	if clear(); mcpNames(t, path, AgentClaude) != "s" {
		t.Fatal("removed a server added after mcp remove")
	}

	// A damaged record keeps everything.
	edit(`{}`)
	addEcho(t, home, "s", AgentClaude)
	if err := os.WriteFile(mcpWrittenPath(), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if log := clear(); !logHas(log, "cannot read its record") || mcpNames(t, path, AgentClaude) != "s" {
		t.Fatalf("damaged record: %v", log)
	}
}

// A server synca copies from one agent to another is synca's in the copy only.
func TestClearProviderAfterSyncKeepsTheSource(t *testing.T) {
	home := realTempHome(t)
	claude := filepath.Join(home, ".claude.json")
	if err := os.WriteFile(claude, []byte(`{"mcpServers":{"mine":{"command":"mine"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	plan, err := PlanSyncMcp(ScopeUser, home, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyPlan(plan, home, ScopeUser, NewDecisions(ConflictSkip)); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"claude", "cursor"} {
		if _, err := ClearProvider(ScopeUser, home, name, false, false); err != nil {
			t.Fatal(err)
		}
	}
	if got := mcpNames(t, claude, AgentClaude); got != "mine" {
		t.Fatalf("claude: %q", got)
	}
	if got := mcpNames(t, filepath.Join(home, ".cursor/mcp.json"), AgentCursor); got != "" {
		t.Fatalf("cursor: %q", got)
	}
}

func TestClearProviderHintKeepsTheProjectScope(t *testing.T) {
	root := realTempHome(t)
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".mcp.json"), []byte(`{"mcpServers":{"mine":{"command":"mine"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	log, err := ClearProvider(ScopeProject, root, "claude", true, false)
	if err != nil {
		t.Fatal(err)
	}
	if !logHas(log, "provider clear claude --scope project --cwd ") {
		t.Fatalf("log %v", log)
	}
}
