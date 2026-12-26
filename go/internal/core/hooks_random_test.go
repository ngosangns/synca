package core

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// Random sequences of everything that changes what `sync hooks` writes, run
// against a small reference of what each agent file may hold. A sync is killed
// before a random file system change now and then. Checked after every step:
// a person's own hooks are still there, and synca's entries are only ones the
// reference allows, so nothing unapproved is ever written and nothing removed
// or disabled survives a sync that finished.

var (
	hookModelAgents = []AgentKind{AgentClaude, AgentGrok, AgentDevin, AgentOpenCode}
	hookModelIDs    = []string{"one", "two", "three"}
)

type hookKill struct{}

// hookCommands lists the commands an agent's hook file runs, in any format.
func hookCommands(t *rapid.T, agent AgentKind) []string {
	var path string
	for _, ad := range hookAdapters() {
		if ad.agent == agent {
			path = ad.path()
		}
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	if agent == AgentOpenCode {
		records, err := parseOpenCodeRecords(data)
		if err != nil {
			t.Fatalf("%s: %v\n%s", path, err, data)
		}
		for _, raw := range records {
			out = append(out, commandOf(raw))
		}
	} else {
		var doc struct {
			Hooks map[string][]struct {
				Hooks []struct{ Command string }
			}
		}
		if err := json.Unmarshal(data, &doc); err != nil {
			t.Fatalf("%s is no longer JSON: %v\n%s", path, err, data)
		}
		for _, groups := range doc.Hooks {
			for _, g := range groups {
				for _, h := range g.Hooks {
					out = append(out, h.Command)
				}
			}
		}
	}
	sort.Strings(out)
	return out
}

func TestModelRandomHookOperations(t *testing.T) {
	oldHome, oldStep := os.Getenv("HOME"), step
	defer func() { os.Setenv("HOME", oldHome); step = oldStep }()
	rapid.Check(t, func(t *rapid.T) {
		home, err := os.MkdirTemp("", "synca-hooks-*")
		if err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(home)
		if home, err = filepath.EvalSymlinks(home); err != nil {
			t.Fatal(err)
		}
		os.Setenv("HOME", home)
		step = func() {}
		for _, d := range []string{".claude", ".grok", ".config/devin", ".config/opencode", ".agents"} {
			if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
				t.Fatal(err)
			}
		}

		hub := map[string]Hook{}
		version := 0
		mine := map[AgentKind][]string{} // the person's own hooks
		// may[agent][id] lists the commands synca's entry for id can be; ""
		// stands for no entry. One value unless a sync was killed.
		may := map[AgentKind]map[string][]string{}
		for _, a := range hookModelAgents {
			may[a] = map[string][]string{}
			for _, id := range hookModelIDs {
				may[a][id] = []string{""}
			}
		}
		var trace []string
		note := func(format string, a ...any) { trace = append(trace, fmt.Sprintf(format, a...)) }
		save := func() {
			if err := SaveHooksFile(&HooksFile{Hooks: hub}); err != nil {
				t.Fatal(err)
			}
		}
		trusted := func(id string) bool {
			trust, err := LoadTrust()
			if err != nil {
				t.Fatal(err)
			}
			return trust.IsTrusted(ScopeUser.String(), id, HookHash(id, hub[id]))
		}
		// after is what a sync that finished must leave: the new command of an
		// approved hook, nothing for one removed, disabled or not for the
		// agent, and whatever was there for one waiting for approval.
		after := func(agent AgentKind, id string) (string, bool) {
			h, ok := hub[id]
			if !ok || !h.HookEnabled() || !h.HookAppliesTo(agent) {
				return "", false
			}
			for _, ad := range hookAdapters() {
				if ad.agent == agent {
					if _, err := ad.render(id, h); err != nil {
						return "", false
					}
				}
			}
			if !trusted(id) {
				return "", true // held
			}
			return h.Handler.Command, false
		}
		check := func(finished bool) {
			for _, agent := range hookModelAgents {
				got := hookCommands(t, agent)
				for _, own := range mine[agent] {
					i := slices.Index(got, own)
					if i < 0 {
						t.Fatalf("%s lost the person's hook %s\n%s", agent, own, strings.Join(trace, "\n"))
					}
					got = slices.Delete(got, i, i+1)
				}
				seen := map[string]string{}
				for _, cmd := range got {
					id := strings.Split(cmd, " ")[0]
					if prev, dup := seen[id]; dup {
						t.Fatalf("%s runs %s twice: %q and %q\n%s", agent, id, prev, cmd, strings.Join(trace, "\n"))
					}
					seen[id] = cmd
				}
				for _, id := range hookModelIDs {
					if !slices.Contains(may[agent][id], seen[id]) {
						t.Fatalf("%s has %q for %s, allowed %q (finished=%t)\n%s", agent, seen[id], id, may[agent][id], finished, strings.Join(trace, "\n"))
					}
					if finished {
						may[agent][id] = []string{seen[id]}
					}
				}
			}
		}

		for range rapid.IntRange(4, 30).Draw(t, "steps") {
			id := rapid.SampledFrom(hookModelIDs).Draw(t, "id")
			switch op := rapid.SampledFrom([]string{"set", "set", "approve", "approve", "sync", "sync", "sync", "killed", "killed", "delete", "toggle", "revoke", "script", "own", "rewrite", "rewrite"}).Draw(t, "op"); op {
			case "set":
				version++
				h := Hook{
					Event:   rapid.SampledFrom([]string{EventPreToolUse, EventStop, EventPermissionRequest}).Draw(t, "event"),
					Handler: HookHandler{Command: fmt.Sprintf("%s v%d", id, version)},
				}
				if h.Event == EventPreToolUse && rapid.Bool().Draw(t, "tools") {
					h.Tools = []string{rapid.SampledFrom([]string{"shell", "web"}).Draw(t, "tool")}
				}
				if rapid.Bool().Draw(t, "limit") {
					h.ExcludeAgents = []string{rapid.SampledFrom([]string{"claude", "grok", "opencode"}).Draw(t, "not")}
				}
				hub[id] = h
				save()
				note("set %s %+v", id, h)
			case "delete":
				delete(hub, id)
				save()
				note("delete %s", id)
			case "toggle":
				if h, ok := hub[id]; ok {
					on := !h.HookEnabled()
					h.Enabled = &on
					hub[id] = h
					save()
					note("enabled %s %t", id, on)
				}
			case "approve", "revoke":
				trust, err := LoadTrust()
				if err != nil {
					t.Fatal(err)
				}
				if h, ok := hub[id]; ok && op == "approve" {
					err = trust.Approve(ScopeUser.String(), id, HookHash(id, h))
				} else if op == "revoke" {
					_, err = trust.Revoke(ScopeUser.String(), id)
				}
				if err != nil {
					t.Fatal(err)
				}
				note("%s %s", op, id)
			case "script":
				version++
				p := filepath.Join(HubHookDir(id), "run.sh")
				_ = os.MkdirAll(filepath.Dir(p), 0o755)
				if err := os.WriteFile(p, fmt.Appendf(nil, "echo %d", version), 0o755); err != nil {
					t.Fatal(err)
				}
				note("script of %s edited", id)
			case "own":
				// The person adds a hook of their own to a settings file.
				agent := rapid.SampledFrom([]AgentKind{AgentClaude, AgentDevin}).Draw(t, "agent")
				var path string
				for _, ad := range hookAdapters() {
					if ad.agent == agent {
						path = ad.path()
					}
				}
				root := map[string]any{}
				if data, err := os.ReadFile(path); err == nil {
					if err := json.Unmarshal(data, &root); err != nil {
						t.Fatal(err)
					}
				}
				hooks, _ := root["hooks"].(map[string]any)
				if hooks == nil {
					hooks = map[string]any{}
					root["hooks"] = hooks
				}
				version++
				cmd := fmt.Sprintf("own-%d", version)
				list, _ := hooks[EventStop].([]any)
				hooks[EventStop] = append(list, map[string]any{"hooks": []any{map[string]any{"type": "command", "command": cmd}}})
				data, _ := json.MarshalIndent(root, "", "  ")
				_ = os.MkdirAll(filepath.Dir(path), 0o755)
				if err := os.WriteFile(path, data, 0o644); err != nil {
					t.Fatal(err)
				}
				mine[agent] = append(mine[agent], cmd)
				note("own %s in %s", cmd, agent)
			case "rewrite":
				// An agent saves its own settings with other key order.
				agent := rapid.SampledFrom([]AgentKind{AgentClaude, AgentDevin}).Draw(t, "rewritten")
				for _, ad := range hookAdapters() {
					if ad.agent != agent {
						continue
					}
					var root map[string]any
					if data, err := os.ReadFile(ad.path()); err == nil && json.Unmarshal(data, &root) == nil {
						data, _ = json.Marshal(root)
						if err := os.WriteFile(ad.path(), data, 0o644); err != nil {
							t.Fatal(err)
						}
						note("%s rewrote its settings", agent)
					}
				}
			case "sync", "killed":
				n, at := 0, -1
				if op == "killed" {
					at = rapid.IntRange(1, 12).Draw(t, "killAt")
				}
				step = func() {
					if n++; n == at {
						panic(hookKill{})
					}
				}
				type change struct {
					next string
					held bool
				}
				want := map[AgentKind]map[string]change{}
				for _, a := range hookModelAgents {
					want[a] = map[string]change{}
					for _, id := range hookModelIDs {
						next, held := after(a, id)
						want[a][id] = change{next, held}
					}
				}
				killed := func() (killed bool) {
					defer func() {
						if r := recover(); r != nil {
							if _, ok := r.(hookKill); !ok {
								panic(r)
							}
							killed = true
						}
					}()
					plan, err := PlanSyncHooks(nil, ConflictSkip)
					if err != nil {
						t.Fatalf("plan: %v\n%s", err, strings.Join(trace, "\n"))
					}
					if log, err := ApplyHooksPlan(plan); err != nil {
						t.Fatalf("apply: %v\n%s\n%s", err, strings.Join(log, "\n"), strings.Join(trace, "\n"))
					}
					return false
				}()
				step = func() {}
				note("%s (at %d, killed %t)", op, at, killed)
				for _, a := range hookModelAgents {
					for _, id := range hookModelIDs {
						w := want[a][id]
						if w.held {
							continue
						}
						if killed {
							if !slices.Contains(may[a][id], w.next) {
								may[a][id] = append(may[a][id], w.next)
							}
						} else {
							may[a][id] = []string{w.next}
						}
					}
				}
				check(!killed)
				continue
			}
			check(false)
		}
	})
}
