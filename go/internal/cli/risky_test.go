package cli

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnknownAgentNameStopsEveryCommand(t *testing.T) {
	home := contractHome(t)
	if _, err := runCLI(t, "mcp", "add", "files", "--command", "/bin/echo"); err != nil {
		t.Fatal(err)
	}
	hub := filepath.Join(home, ".synca", "local", "mcp.json")
	claude := filepath.Join(home, ".claude.json")
	before := mustRead(t, hub) + mustRead(t, claude)
	for _, args := range [][]string{
		{"mcp", "remove", "files", "--yes", "--agents", "calude"},
		{"mcp", "remove", "files", "--yes", "--agents", "claude,calude"},
		{"mcp", "remove", "files", "--yes", "--agents="},
		{"mcp", "remove", "files", "--yes", "--agents"},
		{"mcp", "remove", "files", "--yes", "--agents", "calude", "--agents", "claude"},
		{"mcp", "add", "other", "--command", "/bin/echo", "--agents", "calude"},
		{"mcp", "update", "--agents", "calude"},
		{"mcp", "list", "--agents", "calude"},
		{"skills", "remove", "alpha", "--purge", "--yes", "--agents", "calude"},
		{"skills", "list", "--agents", "calude"},
		{"sync", "all", "--yes", "--agents", "calude"},
		{"hooks", "sync", "--agents", "calude"},
		{"hooks", "remove", "x", "--agents", "calude"},
		{"doctor", "--agents", "calude"},
	} {
		out, err := runCLI(t, args...)
		code, stderr := statusOf(t, err)
		if code != 2 || out != "" || !strings.Contains(stderr, "--agents") {
			t.Errorf("%v: code %d stderr %q out %q", args, code, stderr, out)
		}
	}
	if after := mustRead(t, hub) + mustRead(t, claude); after != before {
		t.Fatal("a rejected command wrote a config")
	}

	out, err := runCLI(t, "mcp", "remove", "files", "--yes", "--agents", "calude", "--json")
	if code, _ := statusOf(t, err); code != 2 {
		t.Fatalf("code %d %s", code, out)
	}
	mustValidate(t, "error.json", decodeOne(t, out))

	// "none" selects no agent: the hub changes and no agent config does.
	agentBefore := mustRead(t, claude)
	if _, err := runCLI(t, "mcp", "add", "hubonly", "--command", "/bin/echo", "--agents", "none"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(mustRead(t, hub), "hubonly") || mustRead(t, claude) != agentBefore {
		t.Fatal("--agents none must change the hub only")
	}
}

func TestMcpUpdateFailureExitsNonZero(t *testing.T) {
	home := setHome(t)
	version, broken := "1.0.0", false
	mcpRegistry(t, func(w http.ResponseWriter, r *http.Request) {
		if broken && strings.Contains(r.URL.Path, "bad") {
			http.Error(w, `{"error":"boom"}`, http.StatusInternalServerError)
			return
		}
		name := "io.test/good"
		if strings.Contains(r.URL.Path, "bad") {
			name = "io.test/bad"
		}
		_, _ = w.Write([]byte(`{"server":{"name":"` + name + `","description":"d","version":"` + version + `",
"packages":[{"registryType":"npm","identifier":"@x/y","version":"` + version + `","transport":{"type":"stdio"}}]},
"_meta":{"io.modelcontextprotocol.registry/official":{"status":"active","isLatest":true}}}`))
	})
	for _, name := range []string{"good", "bad"} {
		if _, err := runCLI(t, "mcp", "install", "io.test/"+name); err != nil {
			t.Fatal(err)
		}
	}
	version, broken = "2.0.0", true
	hub := filepath.Join(home, ".agents", "mcp.json")

	for _, args := range [][]string{
		{"mcp", "update", "--dry-run"},
		{"mcp", "update", "--dry-run", "--json"},
		{"mcp", "update", "bad"},
	} {
		out, err := runCLI(t, args...)
		code, stderr := statusOf(t, err)
		if code != 5 || !strings.Contains(stderr, "mcp update failed for bad") || !strings.Contains(out, "failed: bad") {
			t.Fatalf("%v: code %d stderr %q out %s", args, code, stderr, out)
		}
	}

	// The server that can be updated still is, and --json stays one document.
	out, err := runCLI(t, "mcp", "update", "--json")
	if code, _ := statusOf(t, err); code != 5 {
		t.Fatalf("code %d %s", code, out)
	}
	mustValidate(t, "manage-plan.json", decodeOne(t, out))
	if !strings.Contains(mustRead(t, hub), "@x/y@2.0.0") {
		t.Fatalf("good was not updated: %s", mustRead(t, hub))
	}

	// A server asked for by name that is gone from the hub was not updated.
	writeFile(t, hub, `{"mcpServers":{}}`)
	broken = false
	_, err = runCLI(t, "mcp", "update", "good")
	if code, _ := statusOf(t, err); code != 5 {
		t.Fatalf("missing by name: code %d", code)
	}
	if _, err = runCLI(t, "mcp", "update"); err != nil {
		t.Fatalf("records of removed servers are not failures: %v", err)
	}

	writeFile(t, hub, `{not json`)
	_, err = runCLI(t, "mcp", "update")
	if code, _ := statusOf(t, err); code == 0 {
		t.Fatal("an unreadable hub must not exit 0")
	}
}
