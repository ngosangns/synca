package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// `provider clear` deletes servers from an agent's config, so it may take only
// the ones synca added and nobody changed since. Random sequences of the
// person's edits, synca's adds, removes and syncs, and killed runs, against a
// reference that only knows who wrote each entry.

var ownershipAgents = []AgentKind{AgentClaude, AgentCursor, AgentGrok, AgentOpenCode}

func TestModelClearTakesOnlySyncasServers(t *testing.T) {
	oldHome, oldStep := os.Getenv("HOME"), step
	defer func() { os.Setenv("HOME", oldHome); step = oldStep }()
	t.Setenv("XDG_STATE_HOME", "")
	rapid.Check(t, func(t *rapid.T) {
		home, err := os.MkdirTemp("", "synca-own-*")
		if err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(home)
		if home, err = filepath.EvalSymlinks(home); err != nil {
			t.Fatal(err)
		}
		os.Setenv("HOME", home)
		step = func() {}
		ownWrites.Clear()

		paths := map[AgentKind]string{}
		for _, ap := range McpConfigPaths(ScopeUser, home) {
			paths[ap.Agent] = ap.Path
		}
		entries := func(agent AgentKind) map[string]string {
			out := map[string]string{}
			if _, err := os.Stat(paths[agent]); err != nil {
				return out
			}
			_, servers, _, err := readMcpTable(paths[agent], agent)
			if err != nil {
				t.Fatal(err)
			}
			for name, e := range servers {
				out[name] = mcpEntryHash(e)
			}
			return out
		}
		// made[agent][name] is the entry synca created, while it is still that.
		made := map[AgentKind]map[string]string{}
		for _, a := range ownershipAgents {
			made[a] = map[string]string{}
		}
		maybe := map[AgentKind]map[string]bool{}
		for _, a := range ownershipAgents {
			maybe[a] = map[string]bool{}
		}
		wrote := map[string]bool{}
		var trace []string
		note := func(format string, a ...any) { trace = append(trace, fmt.Sprintf(format, a...)) }
		norm := func(label string) *McpNormalized {
			return &McpNormalized{Transport: "stdio", Command: []string{rapid.SampledFrom([]string{"a", "b", "c"}).Draw(t, label)}}
		}
		// synca runs op and records what it created or rewrote of its own.
		synca := func(what string, op func() error) {
			before := map[AgentKind]map[string]string{}
			for _, a := range ownershipAgents {
				before[a] = entries(a)
			}
			at := 0
			if rapid.IntRange(0, 3).Draw(t, "kill") == 0 {
				at = rapid.IntRange(1, 14).Draw(t, "killAt")
			}
			var opErr error
			killed := crashAt(at, func() { opErr = op() })
			step = func() {}
			note("%s (killed %t, err %v)", what, killed, opErr)
			for _, a := range ownershipAgents {
				now := entries(a)
				for name, hash := range now {
					old, had := before[a][name]
					switch {
					case had && old == hash:
					case !had || made[a][name] == old:
						made[a][name] = hash
						wrote[fmt.Sprint(a, name, hash)] = true
					default:
						delete(made[a], name)
					}
				}
				for name := range made[a] {
					if _, ok := now[name]; !ok {
						delete(made[a], name)
					}
				}
				// A killed run may or may not have recorded what it wrote:
				// removing that entry and keeping it are both right.
				for name, hash := range made[a] {
					if killed && before[a][name] != hash {
						maybe[a][name] = true
					} else if _, had := before[a][name]; !had {
						delete(maybe[a], name) // newly added, and recorded
					}
				}
			}
		}

		for range rapid.IntRange(3, 16).Draw(t, "steps") {
			agent := rapid.SampledFrom(ownershipAgents).Draw(t, "agent")
			name := rapid.SampledFrom([]string{"one", "two"}).Draw(t, "name")
			switch rapid.SampledFrom([]string{"write", "delete", "add", "add", "remove", "sync", "clear", "clear"}).Draw(t, "op") {
			case "write":
				n := norm("mine")
				n.Env = map[string]string{"MINE": "1"}
				// The config writers directly: no record, as for a person.
				write := writeMcpServersJSON
				switch agent {
				case AgentGrok:
					write = writeGrokToml
				case AgentOpenCode:
					write = writeOpencode
				}
				if err := os.MkdirAll(filepath.Dir(paths[agent]), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := write(paths[agent], name, n, false); err != nil {
					t.Fatal(err)
				}
				ownWrites.Clear()
				delete(made[agent], name)
				// The same bytes synca once wrote there cannot be told apart.
				if h := entries(agent)[name]; wrote[fmt.Sprint(agent, name, h)] {
					made[agent][name], maybe[agent][name] = h, true
				} else {
					delete(maybe[agent], name)
				}
				note("person wrote %s in %s", name, agent)
			case "delete":
				if _, err := os.Stat(paths[agent]); err == nil {
					if err := removeMcpFromAgent(paths[agent], agent.String(), name); err != nil {
						t.Fatal(err)
					}
				}
				delete(made[agent], name)
				delete(maybe[agent], name)
				note("person deleted %s in %s", name, agent)
			case "add":
				n := norm("cmd")
				synca("add "+name, func() error { _, _, err := AddMcp(ScopeUser, home, name, n, nil, false); return err })
			case "remove":
				synca("remove "+name, func() error { _, _, err := RemoveMcp(ScopeUser, home, name, nil, false, false); return err })
			case "sync":
				synca("sync", func() error {
					plan, err := PlanSyncMcp(ScopeUser, home, nil, "")
					if err != nil {
						return err
					}
					_, err = ApplyPlan(plan, home, ScopeUser, NewDecisions(ConflictSkip))
					return err
				})
			case "clear":
				before := entries(agent)
				if _, err := ClearProvider(ScopeUser, home, agent.String(), false, false); err != nil {
					t.Fatalf("clear: %v\n%s", err, strings.Join(trace, "\n"))
				}
				after := entries(agent)
				note("clear %s: %d -> %d", agent, len(before), len(after))
				for name, hash := range before {
					_, left := after[name]
					switch ours := made[agent][name] == hash; {
					case !left && !ours:
						t.Fatalf("clear %s removed %s, which synca did not add\n%s", agent, name, strings.Join(trace, "\n"))
					case left && ours && !maybe[agent][name]:
						t.Fatalf("clear %s kept synca's %s\n%s", agent, name, strings.Join(trace, "\n"))
					case left && after[name] != hash:
						t.Fatalf("clear %s rewrote %s\n%s", agent, name, strings.Join(trace, "\n"))
					}
				}
				for name := range made[agent] {
					if _, ok := after[name]; !ok {
						delete(made[agent], name)
					}
				}
			}
		}
	})
}
