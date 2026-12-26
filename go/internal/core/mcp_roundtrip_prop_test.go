package core

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"pgregory.net/rapid"
)

func drawServer(t *rapid.T) *McpNormalized {
	text := rapid.OneOf(rapid.SampledFrom([]string{"x", "a b", "-y", "$HOME", `q"uo'te`, `back\slash`, "Đà Nẵng", "1", "true", "a=b", "#", "[x]"}), rapid.StringMatching(`[ -~]{1,10}`))
	pairs := func(label string, key *rapid.Generator[string]) map[string]string {
		return rapid.MapOfN(key, rapid.OneOf(text, rapid.Just("")), 0, 3).Draw(t, label)
	}
	n := &McpNormalized{Transport: rapid.SampledFrom([]string{"stdio", "http", "sse"}).Draw(t, "transport")}
	if n.Transport == "stdio" {
		n.Command = []string{text.Draw(t, "command")}
		n.Args = rapid.SliceOfN(text, 0, 3).Draw(t, "args")
	} else {
		u := "https://example.test/" + rapid.StringMatching(`[a-z]{0,6}`).Draw(t, "path")
		if n.Transport == "sse" {
			u += "/sse"
		} else if rapid.Bool().Draw(t, "slash") {
			u += "/"
		}
		n.URL = &u
		n.Headers = pairs("headers", rapid.SampledFrom([]string{"Authorization", "X-Api-Key", "x.y"}))
		for k := range n.Headers {
			n.HeaderKeys = append(n.HeaderKeys, k)
		}
	}
	n.Env = pairs("env", rapid.StringMatching(`[A-Z_][A-Z0-9_]{0,6}`))
	for k := range n.Env {
		n.EnvKeys = append(n.EnvKeys, k)
	}
	if rapid.Bool().Draw(t, "hasEnabled") {
		b := rapid.Bool().Draw(t, "enabled")
		n.Enabled = &b
	}
	return n
}

func sameServer(a, b *McpNormalized) bool {
	values := func(m map[string]string) map[string]string {
		if len(m) == 0 {
			return nil
		}
		return m
	}
	return McpFingerprint(a) == McpFingerprint(b) && reflect.DeepEqual(values(a.Env), values(b.Env)) &&
		reflect.DeepEqual(values(a.Headers), values(b.Headers)) && reflect.DeepEqual(a.Enabled, b.Enabled)
}

// Every agent writes a server in its own format. Reading it back must give the
// same server, or sync would see a conflict it made itself, or lose a value.
func TestPropEveryAgentFormatRoundTrips(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	rapid.Check(t, func(t *rapid.T) {
		dir, err := os.MkdirTemp("", "synca-rt-*")
		if err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(dir)
		want := drawServer(t)
		for _, agent := range []AgentKind{AgentClaude, AgentGrok, AgentOpenCode} {
			path := filepath.Join(dir, agent.String())
			write := writeMcpServersJSON
			switch agent {
			case AgentGrok:
				write = writeGrokToml
			case AgentOpenCode:
				write = writeOpencode
			}
			if err := write(path, "srv", want, false); err != nil {
				t.Fatalf("%s: write: %v", agent, err)
			}
			servers, err := ReadMcpServers(agent, path)
			if err != nil {
				t.Fatalf("%s: read: %v", agent, err)
			}
			got := servers["srv"]
			if !sameServer(want, &got) {
				t.Fatalf("%s: wrote %+v, read %+v", agent, *want, got)
			}
		}
	})
}

// A catalog imported on another machine holds the same servers, and importing
// it again changes nothing.
func TestPropCatalogRoundTrips(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "")
	old := os.Getenv("HOME")
	defer os.Setenv("HOME", old)
	rapid.Check(t, func(t *rapid.T) {
		var homes [2]string
		for i := range homes {
			dir, err := os.MkdirTemp("", "synca-cat-*")
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(dir)
			homes[i] = dir
		}
		want := drawServer(t)
		os.Setenv("HOME", homes[0])
		if _, _, err := AddMcp(ScopeUser, homes[0], "srv", want, nil, false); err != nil {
			t.Fatal(err)
		}
		catalog, err := BuildMcpCatalog(ScopeUser, homes[0])
		if err != nil {
			t.Fatal(err)
		}
		file, err := WriteMcpCatalogFile(filepath.Join(homes[0], "catalog.json"), catalog)
		if err != nil {
			t.Fatal(err)
		}
		loaded, err := LoadMcpCatalog(file)
		if err != nil {
			t.Fatalf("own export does not load: %v", err)
		}
		os.Setenv("HOME", homes[1])
		for round, action := range []string{"add", "same"} {
			plan, diffs, err := PlanMcpCatalogImport(ScopeUser, homes[1], file, loaded, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(diffs) != 1 || diffs[0].Action != action {
				t.Fatalf("round %d: diffs %+v, want %s (server %+v)", round, diffs, action, *want)
			}
			if _, err := ApplyManagePlan(plan, nil); err != nil {
				t.Fatal(err)
			}
		}
		servers, err := ReadMcpServers(AgentAgents, LocalMcpPath(ScopeUser, homes[1]))
		if err != nil {
			t.Fatal(err)
		}
		got := servers["srv"]
		if !sameServer(want, &got) {
			t.Fatalf("exported %+v, imported %+v", *want, got)
		}
	})
}
