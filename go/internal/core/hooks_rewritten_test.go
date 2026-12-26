package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func rewrittenHome(t *testing.T) (string, string) {
	t.Helper()
	home := hooksHome(t)
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	saveHub(t, map[string]Hook{"guard": {Event: EventStop, Handler: HookHandler{Command: "run-guard", TimeoutSec: 5}}})
	trustAll(t)
	syncHooks(t, []AgentKind{AgentClaude}, ConflictSkip)
	return home, filepath.Join(home, ".claude", "settings.json")
}

// reorder rewrites a settings file the way a program that decodes and encodes
// it does: same values, other key order and spacing.
func reorder(t *testing.T, path string) {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(readFile(t, path)), &doc); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, string(data))
}

func TestReorderedHookEntryIsStillSyncas(t *testing.T) {
	_, settings := rewrittenHome(t)
	reorder(t, settings)
	syncHooks(t, []AgentKind{AgentClaude}, ConflictSkip)
	if n := strings.Count(readFile(t, settings), "run-guard"); n != 1 {
		t.Fatalf("the hook is in the file %d times:\n%s", n, readFile(t, settings))
	}
	saveHub(t, map[string]Hook{})
	syncHooks(t, []AgentKind{AgentClaude}, ConflictSkip)
	if strings.Contains(readFile(t, settings), "run-guard") {
		t.Fatalf("the removed hook still runs:\n%s", readFile(t, settings))
	}
}

// An entry a person edited is reported and left alone; synca does not add a
// second one that runs beside it.
func TestEditedHookEntryIsNotDoubled(t *testing.T) {
	_, settings := rewrittenHome(t)
	writeFile(t, settings, strings.Replace(readFile(t, settings), `"timeout": 5`, `"timeout": 500`, 1))
	plan, _ := syncHooks(t, []AgentKind{AgentClaude}, ConflictSkip)
	got := readFile(t, settings)
	if strings.Count(got, "run-guard") != 1 || !strings.Contains(got, "500") {
		t.Fatalf("edited entry changed or doubled:\n%s", got)
	}
	if len(plan.Actions) != 1 || plan.Actions[0].Reason != "modified_externally" {
		t.Fatalf("plan = %+v", plan.Actions)
	}
	syncHooks(t, []AgentKind{AgentClaude}, ConflictKeepSource)
	got = readFile(t, settings)
	if strings.Count(got, "run-guard") != 1 || strings.Contains(got, "500") {
		t.Fatalf("keep-source did not restore the hub version:\n%s", got)
	}
}

// One script for two tools: the entry of one hook is never taken for an edited
// entry of the other.
func TestHooksSharingACommandStayApart(t *testing.T) {
	for _, policy := range []ConflictPolicy{ConflictSkip, ConflictKeepSource} {
		_, settings := rewrittenHome(t)
		web := Hook{Event: EventPreToolUse, Tools: []string{"web"}, Handler: HookHandler{Command: "run-guard"}}
		shell := web
		shell.Tools = []string{"shell"}
		saveHub(t, map[string]Hook{"a-web": web, "b-shell": shell})
		trustAll(t)
		syncHooks(t, []AgentKind{AgentClaude}, ConflictSkip)
		dropWeb := func() {
			var doc map[string]map[string][]map[string]any
			if err := json.Unmarshal([]byte(readFile(t, settings)), &doc); err != nil {
				t.Fatal(err)
			}
			var kept []map[string]any
			for _, g := range doc["hooks"]["PreToolUse"] {
				if g["matcher"] == "Bash" {
					kept = append(kept, g)
				}
			}
			doc["hooks"]["PreToolUse"] = kept
			data, _ := json.Marshal(doc)
			writeFile(t, settings, string(data))
		}

		dropWeb()
		syncHooks(t, []AgentKind{AgentClaude}, policy)
		if got := readFile(t, settings); strings.Count(got, "run-guard") != 2 || !strings.Contains(got, "WebFetch") || !strings.Contains(got, `"Bash"`) {
			t.Fatalf("%s: both hooks should be there:\n%s", policy, got)
		}

		dropWeb()
		saveHub(t, map[string]Hook{"b-shell": shell})
		plan, _ := syncHooks(t, []AgentKind{AgentClaude}, policy)
		for _, a := range plan.Actions {
			if a.Hook == "a-web" && a.Reason != "already_absent" {
				t.Fatalf("%s: removing the absent hook: %+v", policy, a)
			}
		}
	}
}
