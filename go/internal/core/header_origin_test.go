package core

import (
	"os"
	"strings"
	"testing"
)

// A header is usually a credential for one server. Adding or importing another
// server under the same name must not send it there.
func TestHeadersStayWithTheirServer(t *testing.T) {
	old := "https://old.example.test/mcp"
	for name, tc := range map[string]struct {
		url  string
		kept bool
	}{
		"same server, new path": {"https://old.example.test/v2/mcp", true},
		"same host, other case": {"https://OLD.example.test/mcp", true},
		"another host":          {"https://new.example.test/mcp", false},
		"another port":          {"https://old.example.test:8443/mcp", false},
		"https to http":         {"http://old.example.test/mcp", false},
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("XDG_STATE_HOME", "")
			first := &McpNormalized{Transport: "http", URL: &old, Headers: map[string]string{"Authorization": "Bearer old-server-token"}}
			if _, _, err := AddMcp(ScopeUser, home, "gated", first, nil, false); err != nil {
				t.Fatal(err)
			}
			url := tc.url
			if _, _, err := AddMcp(ScopeUser, home, "gated", &McpNormalized{Transport: "http", URL: &url}, nil, false); err != nil {
				t.Fatal(err)
			}
			checked := 0
			for _, ap := range McpConfigPaths(ScopeUser, home) {
				data, err := os.ReadFile(ap.Path)
				if err != nil {
					continue
				}
				checked++
				if got := strings.Contains(string(data), "old-server-token"); got != tc.kept {
					t.Errorf("%s (%s): holds the old header = %t, want %t", ap.Agent, ap.Path, got, tc.kept)
				}
			}
			if checked < 7 {
				t.Fatalf("only %d configs were written", checked)
			}
		})
	}
}
