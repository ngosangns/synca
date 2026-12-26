package core

import (
	"os"
	"path/filepath"
	"testing"
)

// The person replaces an entry synca added, and synca writes the old content
// over it again but is killed before it updates its record. The old record must
// not make `provider clear` take that entry: the run that was not killed keeps it.
func TestAKilledWriteOverTheUsersEntryIsNotCleared(t *testing.T) {
	ours := &McpNormalized{Transport: "stdio", Command: []string{"a"}}
	mine := &McpNormalized{Transport: "stdio", Command: []string{"b"}, Env: map[string]string{"MINE": "1"}}
	for _, agent := range []AgentKind{AgentClaude, AgentCursor, AgentGrok, AgentOpenCode} {
		for how, write := range map[string]func(home string) error{
			"add": func(home string) error {
				_, _, err := AddMcp(ScopeUser, home, "two", ours, nil, false)
				return err
			},
			"sync": func(home string) error {
				plan, err := PlanSyncMcp(ScopeUser, home, nil, "")
				if err != nil {
					return err
				}
				_, err = ApplyPlan(plan, home, ScopeUser, NewDecisions(ConflictKeepSource))
				return err
			},
		} {
			for at := 1; at <= 40; at++ {
				home, err := filepath.EvalSymlinks(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				t.Setenv("HOME", home)
				t.Setenv("XDG_STATE_HOME", "")
				ownWrites.Clear()
				var path string
				for _, ap := range McpConfigPaths(ScopeUser, home) {
					if ap.Agent == agent {
						path = ap.Path
					}
				}
				if _, _, err := AddMcp(ScopeUser, home, "two", ours, nil, false); err != nil {
					t.Fatal(err)
				}
				written := entryHashIn(t, path, agent)
				// As a person would: the writers directly, with no record.
				edit := writeMcpServersJSON
				switch agent {
				case AgentGrok:
					edit = writeGrokToml
				case AgentOpenCode:
					edit = writeOpencode
				}
				if err := edit(path, "two", mine, false); err != nil {
					t.Fatal(err)
				}
				ownWrites.Clear()
				if !crashAt(at, func() {
					if err := write(home); err != nil {
						t.Fatal(err)
					}
				}) {
					break
				}
				replaced := entryHashIn(t, path, agent) == written
				if _, err := ClearProvider(ScopeUser, home, agent.String(), false, false); err != nil {
					t.Fatal(err)
				}
				if entryHashIn(t, path, agent) == "" {
					t.Fatalf("%s, %s killed before change %d (entry already rewritten: %t): clear removed it", agent, how, at, replaced)
				}
			}
		}
	}
}

// entryHashIn is the hash of the entry "two" in path, "" when it is gone.
func entryHashIn(t *testing.T, path string, agent AgentKind) string {
	t.Helper()
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	_, hash := mcpEntryHashAt(path, agent, "two")
	return hash
}

// The operations of the random run that found it, with its draws (rapid seed
// 1842678385675166315 of TestModelClearTakesOnlySyncasServers).
func TestClearAfterTheKilledAddCIFound(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", "")
	ownWrites.Clear()
	paths := map[AgentKind]string{}
	for _, ap := range McpConfigPaths(ScopeUser, home) {
		paths[ap.Agent] = ap.Path
	}
	server := func(command string) *McpNormalized {
		return &McpNormalized{Transport: "stdio", Command: []string{command}}
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	add := func(name, command string) error {
		_, _, err := AddMcp(ScopeUser, home, name, server(command), nil, false)
		return err
	}
	person := func(write func(string, string, *McpNormalized, bool) error, agent AgentKind, command string) {
		t.Helper()
		n := server(command)
		n.Env = map[string]string{"MINE": "1"}
		must(write(paths[agent], "two", n, false))
		ownWrites.Clear()
	}

	must(add("two", "c"))
	_, _, err = RemoveMcp(ScopeUser, home, "two", nil, false, false)
	must(err)
	must(add("two", "a"))
	_, err = ClearProvider(ScopeUser, home, "opencode", false, false)
	must(err)
	must(add("one", "b"))
	person(writeMcpServersJSON, AgentCursor, "b")
	person(writeOpencode, AgentOpenCode, "b")
	if !crashAt(3, func() { _ = add("two", "a") }) {
		t.Fatal("the add was not killed")
	}
	plan, err := PlanSyncMcp(ScopeUser, home, nil, "")
	must(err)
	_, err = ApplyPlan(plan, home, ScopeUser, NewDecisions(ConflictSkip))
	must(err)
	must(removeMcpFromAgent(paths[AgentClaude], "claude", "two"))
	person(writeOpencode, AgentOpenCode, "a")

	_, err = ClearProvider(ScopeUser, home, "cursor", false, false)
	must(err)
	if entryHashIn(t, paths[AgentCursor], AgentCursor) == "" {
		t.Fatal("clear removed two, which replaced the person's entry in a killed add")
	}
	if _, one := mcpEntryHashAt(paths[AgentCursor], AgentCursor, "one"); one != "" {
		t.Fatal("clear kept synca's own one")
	}
}
