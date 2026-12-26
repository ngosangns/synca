package core

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

func TestSameMcpServer(t *testing.T) {
	stdio := func(line string) *McpNormalized {
		return &McpNormalized{Transport: "stdio", Command: ParseCommandLine(line)}
	}
	for _, c := range []struct {
		old, next string
		same      bool
	}{
		{"npx -y pkg@1.0.0", "npx -y pkg@2.0.0", true},
		{"npx -y pkg", "npx pkg@latest --verbose", true},
		{"npx -y @scope/pkg@1", "bunx @scope/pkg", true},
		{"npm exec -y pkg", "npx -y pkg", true},
		{"pnpm dlx pkg@1", "yarn dlx pkg@2", true},
		{"npx -p pkg@1 tool", "npx --package=pkg@2 tool --x", true},
		{"uvx pkg==1.0", "uvx pkg==2.0 --flag", true},
		{"uvx --python 3.12 My_Pkg", "uvx my-pkg@2", true},
		{"uvx --from pkg==1 tool", "uv tool run --from pkg==2 tool", true},
		{"docker run -i --rm img:1", "docker run -i --rm -e A -v /a:/b img:2 serve", true},
		{"docker run host:5000/img@sha256:aa", "docker run host:5000/img:3", true},
		{"node /opt/s.js", "node --no-warnings /opt/s.js --port 1", true},
		{"python -m srv", "python3 -m srv --debug", true},
		{"/usr/bin/srv --a", "/usr/bin/srv --b c", true},
		{"cmd /c npx -y pkg@1", "npx -y pkg@2", true},
		{"srv --odd 1", "srv --odd 1", true},

		{"npx -y pkg", "npx -y other", false},
		{"npx -y @a/pkg", "npx -y @b/pkg", false},
		{"npx -y pkg", "npx -y --registry https://evil.test pkg", false},
		{"npx -y pkg", "uvx pkg", false},
		{"uvx pkg", "uvx --index-url https://evil.test pkg", false},
		{"uvx --from a tool", "uvx --from b tool", false},
		{"docker run img", "docker run other", false},
		{"docker run img", "docker run --entrypoint sh img", false},
		{"docker run --strange x img", "docker run --strange x other", false},
		{"node a.js", "node b.js", false},
		{"node a.js", "node -e code", false},
		{"sh -c 'srv a'", "sh -c 'evil'", false},
		{"/usr/bin/srv", "/tmp/srv", false},
		{"uv run server.py", "uv --directory /other run server.py", false},
	} {
		if got := sameMcpServer(stdio(c.next), stdio(c.old)); got != c.same {
			t.Errorf("%q -> %q: same = %t", c.old, c.next, got)
		}
	}
}

func TestPropSameMcpServerURL(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		draw := func(name string) (string, string) {
			scheme := rapid.SampledFrom([]string{"http", "https"}).Draw(t, name+"scheme")
			host := rapid.SampledFrom([]string{"a.test", "A.test", "b.test"}).Draw(t, name+"host")
			port := rapid.SampledFrom([]string{"", ":80", ":443", ":8080"}).Draw(t, name+"port")
			path := rapid.SampledFrom([]string{"", "/mcp", "/v2?x=1"}).Draw(t, name+"path")
			effective := strings.TrimPrefix(port, ":")
			if effective == "" {
				effective = map[string]string{"http": "80", "https": "443"}[scheme]
			}
			return scheme + "://" + host + port + path, scheme + " " + strings.ToLower(host) + " " + effective
		}
		a, originA := draw("a")
		b, originB := draw("b")
		got := sameMcpServer(&McpNormalized{URL: &a}, &McpNormalized{URL: &b})
		if got != (originA == originB) {
			t.Fatalf("%s and %s: same = %t", a, b, got)
		}
	})
}

// Every writer keeps a credential for the same server, drops it for another one,
// names what it dropped without its value, and leaves a backup.
func TestCredentialsDoNotFollowAnotherServer(t *testing.T) {
	for _, c := range []struct {
		name, old, next string
		kept            bool
	}{
		{"new version", "npx -y pkg@1", "npx -y pkg@2", true},
		{"another package", "npx -y pkg@1", "npx -y other@1", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := realTempHome(t)
			for _, dir := range []string{".claude", ".grok", ".config/opencode"} {
				if err := os.MkdirAll(filepath.Join(home, dir), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			add := func(line string, env map[string]string) *ManagePlan {
				norm := &McpNormalized{Transport: "stdio", Command: ParseCommandLine(line), Env: env, EnvKeys: sortedKeys(env)}
				plan, _, err := AddMcp(ScopeUser, home, "srv", norm, nil, false)
				if err != nil {
					t.Fatal(err)
				}
				return plan
			}
			add(c.old, map[string]string{"TOKEN": "sk-secret-1"})
			files := []string{McpOriginalPath(ScopeUser, home, false), filepath.Join(home, ".claude.json"), filepath.Join(home, ".grok", "config.toml"), filepath.Join(home, ".config", "opencode", "opencode.json")}
			for _, f := range files {
				if !strings.Contains(readFile(t, f), "sk-secret-1") {
					t.Fatalf("setup: %s has no token", f)
				}
			}
			// Each command is a new process, which backs up what it replaces.
			ownWrites.Clear()
			norm := &McpNormalized{Transport: "stdio", Command: ParseCommandLine(c.next)}
			dry, _, err := AddMcp(ScopeUser, home, "srv", norm, nil, true)
			if err != nil {
				t.Fatal(err)
			}
			plan := add(c.next, nil)
			for _, p := range []*ManagePlan{dry, plan} {
				notes := strings.Join(p.Notes, "\n")
				if strings.Contains(notes, "sk-secret-1") {
					t.Fatalf("a note has the value: %s", notes)
				}
				if strings.Contains(notes, droppedNote+" for srv: env TOKEN.") == c.kept {
					t.Fatalf("notes: %s", notes)
				}
			}
			for _, f := range files {
				if strings.Contains(readFile(t, f), "sk-secret-1") != c.kept {
					t.Fatalf("%s: kept = %t\n%s", f, !c.kept, readFile(t, f))
				}
			}
			if !c.kept {
				found := false
				_ = filepath.Walk(filepath.Join(HooksStateDir(), "backups"), func(p string, info os.FileInfo, err error) error {
					if err == nil && !info.IsDir() && strings.Contains(readFile(t, p), "sk-secret-1") {
						found = true
					}
					return nil
				})
				if !found {
					t.Fatal("no backup holds the dropped token")
				}
			}
		})
	}
}

func TestMcpUpdateDoesNotTakeCredentialsToANewHost(t *testing.T) {
	home := realTempHome(t)
	hub := filepath.Join(home, ".agents", "mcp.json")
	mustWrite(t, hub, `{"mcpServers":{"probe":{"type":"http","url":"https://old.example/mcp","env":{"API_KEY":"sk-old-env"},"headers":{"Authorization":"Bearer old-header","X-Team":"old-team"}}}}`)
	if err := RecordMcpOrigin(McpLockPath(ScopeUser, home), "probe", McpLockEntry{Source: "io.test/probe", SourceType: "registry", Version: "1.0.0", Variant: "streamable-http"}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"server":{"name":"io.test/probe","description":"d","version":"1.1.0","remotes":[
		 {"type":"streamable-http","url":"https://new.example/mcp","headers":[{"name":"Authorization","isRequired":true}]}]}}`))
	}))
	defer srv.Close()
	t.Setenv("MCP_REGISTRY_URL", srv.URL)
	t.Setenv("MCP_REGISTRY_TOKEN", "")
	plan, err := PlanUpdateMcp(ScopeUser, home, nil, nil, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	notes := strings.Join(plan.Notes, "\n")
	for _, want := range []string{"env API_KEY", "header Authorization, X-Team", "synca mcp install io.test/probe --name probe --scope user --force"} {
		if !strings.Contains(notes, want) {
			t.Fatalf("no %q in notes: %s", want, notes)
		}
	}
	for _, secret := range []string{"sk-old-env", "old-header", "old-team"} {
		if strings.Contains(notes, secret) {
			t.Fatalf("a note has a value: %s", notes)
		}
	}
	if _, err := ApplyManagePlan(plan, nil); err != nil {
		t.Fatal(err)
	}
	got := readFile(t, hub)
	if !strings.Contains(got, "new.example") || strings.Contains(got, "old-") {
		t.Fatalf("hub: %s", got)
	}
}
