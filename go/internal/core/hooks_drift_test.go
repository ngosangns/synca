package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// claudeHook puts one approved Stop hook in the hub and syncs it to Claude,
// returning the settings file it wrote.
func claudeHook(t *testing.T) (home, settings string) {
	t.Helper()
	home = hooksHome(t)
	settings = filepath.Join(home, ".claude/settings.json")
	writeFile(t, settings, `{"model":"mine"}`)
	saveHub(t, map[string]Hook{"h": {Event: "Stop", Handler: HookHandler{Command: "echo synca-hook", TimeoutSec: 11}}})
	trustAll(t)
	syncHooks(t, []AgentKind{AgentClaude}, ConflictSkip)
	if !strings.Contains(readFile(t, settings), "echo synca-hook") {
		t.Fatalf("not written: %s", readFile(t, settings))
	}
	return home, settings
}

func actionFor(t *testing.T, p *HooksPlan, hook string) HookAction {
	t.Helper()
	for _, a := range p.Actions {
		if a.Hook == hook {
			return a
		}
	}
	t.Fatalf("no action for %s in %+v", hook, p.Actions)
	return HookAction{}
}

// A hook the person edited in the agent's file is theirs to keep until they
// choose synca's version.
func TestAHandEditedHookIsAConflict(t *testing.T) {
	_, settings := claudeHook(t)
	edited := strings.Replace(readFile(t, settings), "11", "99", 1)
	writeFile(t, settings, edited)
	// The hub changes too, so there is something to write.
	saveHub(t, map[string]Hook{"h": {Event: "Stop", Handler: HookHandler{Command: "echo synca-hook", TimeoutSec: 22}}})
	trustAll(t)

	plan, _ := syncHooks(t, []AgentKind{AgentClaude}, ConflictSkip)
	if a := actionFor(t, plan, "h"); a.Kind != "conflict_hook" || a.Reason != "modified_externally" {
		t.Errorf("skip: %+v", a)
	}
	if readFile(t, settings) != edited {
		t.Errorf("the edit was overwritten: %s", readFile(t, settings))
	}

	plan, _ = syncHooks(t, []AgentKind{AgentClaude}, ConflictKeepSource)
	if a := actionFor(t, plan, "h"); a.Kind != "update_hook" || a.Reason != "keep-source" {
		t.Errorf("keep-source: %+v", a)
	}
	got := readFile(t, settings)
	if strings.Contains(got, "99") || !strings.Contains(got, "22") || !strings.Contains(got, `"mine"`) {
		t.Errorf("after keep-source: %s", got)
	}
	if strings.Count(got, "echo synca-hook") != 1 {
		t.Errorf("duplicated: %s", got)
	}
}

func TestAHookRemovedByHandIsWrittenAgainOrForgotten(t *testing.T) {
	_, settings := claudeHook(t)
	writeFile(t, settings, `{"model":"mine"}`)
	plan, _ := syncHooks(t, []AgentKind{AgentClaude}, ConflictSkip)
	if a := actionFor(t, plan, "h"); a.Kind != "write_hook" || a.Reason != "missing_from_file" {
		t.Errorf("rewrite: %+v", a)
	}

	writeFile(t, settings, `{"model":"mine"}`)
	saveHub(t, map[string]Hook{})
	plan, _ = syncHooks(t, []AgentKind{AgentClaude}, ConflictSkip)
	if a := actionFor(t, plan, "h"); a.Reason != "already_absent" {
		t.Errorf("forget: %+v", a)
	}
	if got := readFile(t, settings); got != `{"model":"mine"}` {
		t.Errorf("rewrote a file with nothing to remove: %s", got)
	}
}

// Moving a hook to another event leaves no copy behind on the old one.
func TestAHookMovedToAnotherEventLeavesTheOld(t *testing.T) {
	_, settings := claudeHook(t)
	saveHub(t, map[string]Hook{"h": {Event: "SessionStart", Handler: HookHandler{Command: "echo synca-hook"}}})
	trustAll(t)
	syncHooks(t, []AgentKind{AgentClaude}, ConflictSkip)
	got := readFile(t, settings)
	if strings.Contains(got, `"Stop"`) || !strings.Contains(got, `"SessionStart"`) || strings.Count(got, "echo synca-hook") != 1 {
		t.Errorf("after the move: %s", got)
	}
}

// Settings saved by the agent between the plan and the apply are not replaced.
func TestHooksApplyRefusesAFileThatChanged(t *testing.T) {
	_, settings := claudeHook(t)
	saveHub(t, map[string]Hook{})
	plan, err := PlanSyncHooks([]AgentKind{AgentClaude}, ConflictSkip)
	if err != nil {
		t.Fatal(err)
	}
	newer := strings.Replace(readFile(t, settings), "mine", "theirs", 1)
	writeFile(t, settings, newer)
	log, err := ApplyHooksPlan(plan)
	if err == nil || !strings.Contains(err.Error(), "file_changed_during_apply") {
		t.Fatalf("apply: %v %v", err, log)
	}
	if readFile(t, settings) != newer {
		t.Errorf("replaced: %s", readFile(t, settings))
	}
	// Run again: the hook goes and the newer setting stays.
	syncHooks(t, []AgentKind{AgentClaude}, ConflictSkip)
	got := readFile(t, settings)
	if strings.Contains(got, "echo synca-hook") || !strings.Contains(got, "theirs") {
		t.Errorf("second run: %s", got)
	}
}

func TestHooksApplyNeedsABackup(t *testing.T) {
	home, settings := claudeHook(t)
	before := readFile(t, settings)
	saveHub(t, map[string]Hook{})
	backups := filepath.Join(HooksStateDir(), "backups")
	if !within(backups, home) {
		t.Fatalf("state outside the temp home: %s", backups)
	}
	if err := os.RemoveAll(backups); err != nil {
		t.Fatal(err)
	}
	writeFile(t, backups, "not a folder")
	plan, err := PlanSyncHooks([]AgentKind{AgentClaude}, ConflictSkip)
	if err != nil {
		t.Fatal(err)
	}
	log, err := ApplyHooksPlan(plan)
	if err == nil || !strings.Contains(strings.Join(log, "\n"), "backup") {
		t.Fatalf("apply: %v %v", err, log)
	}
	if readFile(t, settings) != before {
		t.Error("written without a backup")
	}
}

// A damaged approval or ownership record stops the sync: guessing either would
// write unapproved hooks or remove ones that are not synca's.
func TestDamagedHookStateStopsTheSync(t *testing.T) {
	for _, file := range []func() string{trustPath, lockPath} {
		_, settings := claudeHook(t)
		before := readFile(t, settings)
		saveHub(t, map[string]Hook{})
		writeFile(t, file(), "{ broken")
		if _, err := PlanSyncHooks(nil, ConflictSkip); err == nil || !strings.Contains(err.Error(), "not valid JSON") {
			t.Errorf("%s: %v", filepath.Base(file()), err)
		}
		if readFile(t, settings) != before || readFile(t, file()) != "{ broken" {
			t.Errorf("%s: something was written", filepath.Base(file()))
		}
	}
}
