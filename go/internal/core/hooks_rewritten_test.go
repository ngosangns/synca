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
