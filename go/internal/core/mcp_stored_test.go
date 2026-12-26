package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const storedSecret = "stored-token-value"

// storedServers are one command and one remote server: env and headers.
var storedServers = map[string]func(value string) *McpNormalized{
	"env": func(value string) *McpNormalized {
		return &McpNormalized{Transport: "stdio", Command: []string{"srv"},
			Env: map[string]string{"TOKEN": value}, EnvKeys: []string{"TOKEN"}}
	},
	"header": func(value string) *McpNormalized {
		url := "https://one.example.test/mcp"
		return &McpNormalized{Transport: "http", URL: &url,
			Headers: map[string]string{"Authorization": value}, HeaderKeys: []string{"Authorization"}}
	},
}

func storedScope(t *testing.T, scope Scope) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", "")
	if scope == ScopeUser {
		return home
	}
	project := t.TempDir()
	if err := os.Mkdir(filepath.Join(project, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	return project
}

// storedValues reads the value of TOKEN or Authorization from every config that
// has the server, keyed by path. A config without the name is left out.
func storedValues(t *testing.T, scope Scope, cwd, server string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, ap := range McpConfigPaths(scope, cwd) {
		servers, err := ReadMcpServers(ap.Agent, ap.Path)
		if err != nil {
			continue
		}
		n, ok := servers[server]
		if !ok {
			continue
		}
		if v, ok := n.Env["TOKEN"]; ok {
			out[ap.Path] = v
		}
		if v, ok := n.Headers["Authorization"]; ok {
			out[ap.Path] = v
		}
	}
	return out
}

func allAre(t *testing.T, got map[string]string, want string, atLeast int) {
	t.Helper()
	if len(got) < atLeast {
		t.Fatalf("only %d configs hold the name: %v", len(got), got)
	}
	for path, v := range got {
		if v != want {
			t.Errorf("%s holds %q, want %q", path, v, want)
		}
	}
}

func add(t *testing.T, scope Scope, cwd string, norm *McpNormalized, agents []AgentKind) *ManagePlan {
	t.Helper()
	plan, _, err := AddMcp(scope, cwd, "srv", norm, agents, false)
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

// Every format (JSON hubs and agents, opencode, Grok TOML) is among the configs
// each scope writes; Grok has no project config.
func TestABlankKeepsTheStoredValue(t *testing.T) {
	for _, scope := range []Scope{ScopeUser, ScopeProject} {
		for kind, server := range storedServers {
			t.Run(scope.String()+" "+kind, func(t *testing.T) {
				cwd := storedScope(t, scope)
				add(t, scope, cwd, server(storedSecret), nil)
				written := len(storedValues(t, scope, cwd, "srv"))

				plan, _, err := AddMcp(scope, cwd, "srv", server(""), nil, true)
				if err != nil {
					t.Fatal(err)
				}
				notes := strings.Join(plan.Notes, "\n")
				if !strings.Contains(notes, "stored value kept") || strings.Contains(notes, storedSecret) {
					t.Errorf("plan notes: %s", notes)
				}
				add(t, scope, cwd, server(""), nil)
				allAre(t, storedValues(t, scope, cwd, "srv"), storedSecret, written)
				if written < 4 {
					t.Fatalf("only %d configs written", written)
				}
			})
		}
	}
}

func TestABlankOnANewServerStaysBlank(t *testing.T) {
	for kind, server := range storedServers {
		t.Run(kind, func(t *testing.T) {
			cwd := storedScope(t, ScopeUser)
			plan := add(t, ScopeUser, cwd, server(""), nil)
			if strings.Contains(strings.Join(plan.Notes, "\n"), "kept") {
				t.Errorf("plan notes: %v", plan.Notes)
			}
			got := storedValues(t, ScopeUser, cwd, "srv")
			// Writers leave an empty map out, not an empty value.
			allAre(t, got, "", 4)
		})
	}
}

// An agent that had its own value keeps it, and one that gets the server now is
// given the value from the hub.
func TestAKeptValueIsEachConfigsOwn(t *testing.T) {
	cwd := storedScope(t, ScopeUser)
	server := storedServers["env"]
	add(t, ScopeUser, cwd, server(storedSecret), []AgentKind{AgentClaude})
	claude := filepath.Join(cwd, ".claude.json")
	if err := putMcp(claude, AgentClaude, "srv", server("claude-own"), true); err != nil {
		t.Fatal(err)
	}
	add(t, ScopeUser, cwd, server(""), nil)
	got := storedValues(t, ScopeUser, cwd, "srv")
	if got[claude] != "claude-own" {
		t.Errorf("claude holds %q", got[claude])
	}
	delete(got, claude)
	allAre(t, got, storedSecret, 4)
}

// The rule that a credential belongs to one server wins over keeping.
func TestABlankDoesNotCarryAValueToAnotherServer(t *testing.T) {
	for kind, change := range map[string]func(*McpNormalized){
		"env":    func(n *McpNormalized) { n.Command = []string{"other"} },
		"header": func(n *McpNormalized) { url := "https://two.example.test/mcp"; n.URL = &url },
	} {
		for _, scope := range []Scope{ScopeUser, ScopeProject} {
			t.Run(scope.String()+" "+kind, func(t *testing.T) {
				cwd := storedScope(t, scope)
				server := storedServers[kind]
				add(t, scope, cwd, server(storedSecret), nil)
				next := server("")
				change(next)
				plan := add(t, scope, cwd, next, nil)
				notes := strings.Join(plan.Notes, "\n")
				if !strings.Contains(notes, droppedNote) || strings.Contains(notes, "stored value kept") {
					t.Errorf("plan notes: %s", notes)
				}
				for path, v := range storedValues(t, scope, cwd, "srv") {
					if v == storedSecret {
						t.Errorf("%s sends the old value to another server", path)
					}
				}
			})
		}
	}
}

func TestUnsetRemovesAStoredValueEverywhere(t *testing.T) {
	for _, scope := range []Scope{ScopeUser, ScopeProject} {
		for kind, server := range storedServers {
			t.Run(scope.String()+" "+kind, func(t *testing.T) {
				cwd := storedScope(t, scope)
				add(t, scope, cwd, server(storedSecret), nil)
				next := server("")
				next.Env, next.EnvKeys, next.Headers, next.HeaderKeys = nil, nil, nil, nil
				if kind == "env" {
					next.UnsetEnv = []string{"TOKEN"}
				} else {
					next.UnsetHeaders = []string{"Authorization"}
				}
				plan := add(t, scope, cwd, next, nil)
				if !strings.Contains(strings.Join(plan.Notes, "\n"), ": removed") {
					t.Errorf("plan notes: %v", plan.Notes)
				}
				if got := storedValues(t, scope, cwd, "srv"); len(got) > 0 {
					t.Errorf("still there: %v", got)
				}
			})
		}
	}
}

func TestImportingABlankKeepsTheStoredValue(t *testing.T) {
	for _, scope := range []Scope{ScopeUser, ScopeProject} {
		t.Run(scope.String(), func(t *testing.T) {
			cwd := storedScope(t, scope)
			add(t, scope, cwd, storedServers["env"](storedSecret), nil)
			next := storedServers["env"]("")
			next.Env["MORE"], next.EnvKeys = "x", []string{"MORE", "TOKEN"}
			catalog := &McpCatalog{Version: McpCatalogVersion, Servers: map[string]McpCatalogServer{"srv": {Config: *next}}}
			plan, _, err := PlanMcpCatalogImport(scope, cwd, "list.json", catalog, nil)
			if err != nil {
				t.Fatal(err)
			}
			notes := strings.Join(plan.Notes, "\n")
			if !strings.Contains(notes, "env TOKEN of srv: stored value kept") || strings.Contains(notes, storedSecret) {
				t.Errorf("plan notes: %s", notes)
			}
			if _, err := ApplyManagePlan(plan, nil); err != nil {
				t.Fatal(err)
			}
			allAre(t, storedValues(t, scope, cwd, "srv"), storedSecret, 4)
		})
	}
}
