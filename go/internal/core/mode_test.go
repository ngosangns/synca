package core

import (
	"os"
	"path/filepath"
	"testing"
)

// Agent configs carry credentials. A rewrite must not widen who can read one,
// nor take away access the user gave.
func TestMcpRewriteKeepsTheFileMode(t *testing.T) {
	for _, mode := range []os.FileMode{0o600, 0o640, 0o644} {
		t.Setenv("HOME", t.TempDir())
		path := filepath.Join(HomeDir(), ".claude.json")
		writeFile(t, path, `{"mcpServers":{}}`)
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		url := "https://mcp.example.com"
		if err := WriteMcpToAgent(path, AgentClaude, "one", &McpNormalized{Transport: "http", URL: &url}); err != nil {
			t.Fatal(err)
		}
		st, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != mode {
			t.Errorf("mode %o became %o", mode, st.Mode().Perm())
		}
	}
}
