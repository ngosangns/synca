package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// One script often serves several hooks: for Edit and for Bash, or twice over.
// Hooks here share their command, with different matchers and with equal ones,
// while a person deletes and edits entries. An entry a person edited carries
// the timeout 999.

type claudeEntry struct {
	event, matcher, group string
	edited                bool
}

func claudeEntries(t interface{ Fatal(...any) }, path string) []claudeEntry {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var doc struct{ Hooks map[string][]hookGroupJSON }
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	var out []claudeEntry
	for event, groups := range doc.Hooks {
		for _, g := range groups {
			raw, _ := encodeJSON(g)
			out = append(out, claudeEntry{event, g.Matcher, event + " " + compactHash(raw), g.Hooks[0].Timeout == 999})
		}
	}
	return out
}

func TestModelHooksSharingACommand(t *testing.T) {
	oldHome, oldStep := os.Getenv("HOME"), step
	defer func() { os.Setenv("HOME", oldHome); step = oldStep }()
	ids := []string{"one", "two", "three"}
	rapid.Check(t, func(t *rapid.T) {
		home, err := os.MkdirTemp("", "synca-shared-*")
		if err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(home)
		if home, err = filepath.EvalSymlinks(home); err != nil {
			t.Fatal(err)
		}
		os.Setenv("HOME", home)
		if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
			t.Fatal(err)
		}
		var claude hookAdapter
		for _, ad := range hookAdapters() {
			if ad.agent == AgentClaude {
				claude = ad
			}
		}
		path := claude.path()
		hub := map[string]Hook{}
		last := map[string]string{} // the matcher a hook was last synced with
		var trace []string
		note := func(s ...string) { trace = append(trace, strings.Join(s, " ")) }
		fail := func(msg string) {
			data, _ := os.ReadFile(path)
			t.Fatalf("%s\n%s\n%s", msg, strings.Join(trace, "\n"), data)
		}
		sync := func(policy ConflictPolicy) {
			plan, err := PlanSyncHooks([]AgentKind{AgentClaude}, policy)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := ApplyHooksPlan(plan); err != nil {
				t.Fatal(err)
			}
			note("sync", policy.String())
			got := claudeEntries(t, path)
			edited := func(matcher string) bool {
				return slices.ContainsFunc(got, func(e claudeEntry) bool { return e.edited && e.matcher == matcher })
			}
			kind, reason := map[string]string{}, map[string]string{}
			for _, a := range plan.Actions {
				kind[a.Hook], reason[a.Hook] = a.Kind, a.Reason
			}
			want := map[string]bool{}
			// Matchers other hooks have, or had at the last sync.
			matchers := map[string]map[string]bool{}
			for _, id := range ids {
				if m, ok := last[id]; ok {
					matchers[id] = map[string]bool{m: true}
				}
				if h, ok := hub[id]; ok {
					rh, err := claude.render(id, h)
					if err != nil {
						t.Fatal(err)
					}
					if matchers[id] == nil {
						matchers[id] = map[string]bool{}
					}
					matchers[id][itemMatcher(rh.Group)] = true
				}
			}
			noOnes := func(id string) bool {
				return slices.ContainsFunc(got, func(e claudeEntry) bool {
					if !e.edited {
						return false
					}
					for other, has := range matchers {
						if other != id && has[e.matcher] {
							return false
						}
					}
					return true
				})
			}
			for _, id := range ids {
				h, ok := hub[id]
				if !ok {
					if m, was := last[id]; was && reason[id] == "modified_externally" && !edited(m) && !noOnes(id) {
						fail(id + " is reported as kept, but its entry was not edited")
					}
					delete(last, id)
					continue
				}
				rh, err := claude.render(id, h)
				if err != nil {
					t.Fatal(err)
				}
				// A conflict leaves the entry synca last recorded, with its matcher.
				before, was := last[id]
				if kind[id] != "conflict_hook" {
					last[id] = itemMatcher(rh.Group)
				}
				group := rh.Event + " " + rh.Hash
				want[group] = true
				if slices.ContainsFunc(got, func(e claudeEntry) bool { return e.group == group }) {
					continue
				}
				if policy == ConflictSkip && kind[id] == "conflict_hook" && (edited(itemMatcher(rh.Group)) || was && (edited(before) || noOnes(id))) {
					continue
				}
				fail(id + " is not in the file (" + kind[id] + ")")
			}
			seen := map[string]bool{}
			for _, e := range got {
				if !e.edited && !want[e.group] {
					fail("an entry no hook asks for is still there: " + e.group)
				}
				if !e.edited && seen[e.group] {
					fail("an entry is there twice: " + e.group)
				}
				seen[e.group] = true
			}
		}

		for range rapid.IntRange(4, 30).Draw(t, "steps") {
			id := rapid.SampledFrom(ids).Draw(t, "id")
			switch op := rapid.SampledFrom([]string{"set", "set", "sync", "sync", "keep", "delete", "drop", "edit"}).Draw(t, "op"); op {
			case "set":
				h := Hook{Event: EventPreToolUse, Handler: HookHandler{Command: "run", TimeoutSec: rapid.SampledFrom([]int{5, 5, 7}).Draw(t, "timeout")}}
				if tool := rapid.SampledFrom([]string{"", "shell", "web"}).Draw(t, "tool"); tool != "" {
					h.Tools = []string{tool}
				}
				hub[id] = h
				if err := SaveHooksFile(&HooksFile{Hooks: hub}); err != nil {
					t.Fatal(err)
				}
				trust, err := LoadTrust()
				if err != nil {
					t.Fatal(err)
				}
				if err := trust.Approve(ScopeUser.String(), id, HookHash(id, h)); err != nil {
					t.Fatal(err)
				}
				note("set", id, strings.Join(h.Tools, ""))
			case "delete":
				delete(hub, id)
				if err := SaveHooksFile(&HooksFile{Hooks: hub}); err != nil {
					t.Fatal(err)
				}
				note("delete", id)
			case "sync":
				sync(ConflictSkip)
			case "keep":
				sync(ConflictKeepSource)
			case "drop", "edit":
				data, err := os.ReadFile(path)
				if err != nil {
					continue
				}
				var root struct {
					Hooks map[string][]hookGroupJSON `json:"hooks"`
				}
				if err := json.Unmarshal(data, &root); err != nil {
					t.Fatal(err)
				}
				list := root.Hooks["PreToolUse"]
				if len(list) == 0 {
					continue
				}
				i := rapid.IntRange(0, len(list)-1).Draw(t, "entry")
				if op == "drop" {
					list = slices.Delete(list, i, i+1)
				} else {
					list[i].Hooks[0].Timeout = 999
				}
				root.Hooks["PreToolUse"] = list
				data, _ = json.MarshalIndent(root, "", "  ")
				if err := os.WriteFile(path, data, 0o644); err != nil {
					t.Fatal(err)
				}
				note(op, "entry")
			}
		}
	})
}
