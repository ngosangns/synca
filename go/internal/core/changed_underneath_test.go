package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// onStep runs change once, at the last moment before synca's next change to the
// file system: another program saving at the worst time.
func onStep(t *testing.T, change func()) {
	t.Helper()
	old := step
	done := false
	step = func() {
		if !done {
			done = true
			change()
		}
	}
	t.Cleanup(func() { step = old })
}

// Another program saves a config between synca's read and its rename. Its
// version is newer than what synca read, so synca must not replace it.
func TestAConfigSavedByAnotherProgramIsNotReplaced(t *testing.T) {
	url := "https://mcp.example.com"
	norm := &McpNormalized{Transport: "http", URL: &url}
	json := `{"mcpServers":{"mine":{"command":"x"}}}`
	for _, c := range []struct {
		name, file, before string
		write              func(path string) error
	}{
		{"add json", ".claude.json", json, func(p string) error { return WriteMcpToAgent(p, AgentClaude, "one", norm) }},
		{"add json, new file", ".claude.json", "", func(p string) error { return WriteMcpToAgent(p, AgentClaude, "one", norm) }},
		{"add toml", ".grok/config.toml", "[mcp_servers.mine]\ncommand = \"x\"\n", func(p string) error { return WriteMcpToAgent(p, AgentGrok, "one", norm) }},
		{"add opencode", "opencode.json", `{"mcp":{}}`, func(p string) error { return WriteMcpToAgent(p, AgentOpenCode, "one", norm) }},
		{"hub", "mcp.json", json, func(p string) error { return UpsertMcpJSONHub(p, "one", norm) }},
		{"remove json", ".claude.json", json, func(p string) error { return removeMcpFromAgent(p, "claude", "mine") }},
		{"remove toml", ".grok/config.toml", "[mcp_servers.mine]\ncommand = \"x\"\n", func(p string) error { return removeMcpFromAgent(p, "grok", "mine") }},
		{"remove opencode", "opencode.json", `{"mcp":{"mine":{}}}`, func(p string) error { return removeMcpFromAgent(p, "opencode", "mine") }},
		{"remove hub", "mcp.json", json, func(p string) error { return removeMcpFromJSONHub(p, "mine") }},
		{"skills lock", ".skill-lock.json", `{"version":3,"skills":{}}`, func(p string) error { return RecordOrigin(p, "one", LockEntry{Source: "a/b"}) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			path := filepath.Join(home, c.file)
			if c.before != "" {
				writeFile(t, path, c.before)
			}
			const theirs = "saved by the agent"
			onStep(t, func() { writeFile(t, path, theirs) })
			err := c.write(path)
			if err == nil || !strings.Contains(err.Error(), "changed while") {
				t.Errorf("error is %v", err)
			}
			if got, _ := os.ReadFile(path); string(got) != theirs {
				t.Errorf("the other program's save is gone, the file is %s", got)
			}
			if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".synca-*")); len(left) > 0 {
				t.Errorf("left behind %v", left)
			}
		})
	}
}

func TestClearProviderKeepsASaveByAnotherProgram(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, ".claude.json")
	writeFile(t, path, `{"mcpServers":{"mine":{"command":"x"}}}`)
	onStep(t, func() { writeFile(t, path, "theirs") })
	if _, err := ClearProvider(ScopeUser, home, "claude", false, true); err == nil {
		t.Error("the clear reported success")
	}
	if got, _ := os.ReadFile(path); string(got) != "theirs" {
		t.Errorf("the file is %s", got)
	}
}

// remove plans first and may then wait for another synca run. What it deletes
// must still be what it planned to delete.
func TestRemoveChecksAgainBeforeItDeletes(t *testing.T) {
	const mine = "---\nname: demo\n---\nmy own words"
	for _, purge := range []bool{false, true} {
		for _, where := range []string{".claude/skills/demo", ".agents/skills/demo", ".synca/local/skills/demo"} {
			t.Run(where+map[bool]string{true: " purge", false: ""}[purge], func(t *testing.T) {
				home := t.TempDir()
				t.Setenv("HOME", home)
				src := filepath.Join(t.TempDir(), "demo")
				writeFile(t, filepath.Join(src, "SKILL.md"), "---\nname: demo\n---\nv1")
				if _, _, err := InstallSkill(ScopeUser, home, src, nil, false); err != nil {
					t.Fatal(err)
				}
				plan, err := PlanRemoveSkill(ScopeUser, home, "demo", nil, purge)
				if err != nil {
					t.Fatal(err)
				}
				path := filepath.Join(home, where)
				if err := os.RemoveAll(path); err != nil {
					t.Fatal(err)
				}
				writeFile(t, filepath.Join(path, "SKILL.md"), mine)
				_, err = ApplyManagePlan(plan, nil)
				if got, _ := os.ReadFile(filepath.Join(path, "SKILL.md")); string(got) != mine {
					t.Fatalf("a folder put there after the plan is gone (%v)", err)
				}
			})
		}
	}
}

// Without --purge an agent's real folder goes only because a home holds the
// same. If the home's copy is gone by then, the folder is the last one.
func TestRemoveKeepsTheLastCopy(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	const body = "---\nname: demo\n---\nonly copy"
	hub := filepath.Join(home, ".synca/local/skills/demo")
	agent := filepath.Join(home, ".claude/skills/demo")
	writeFile(t, filepath.Join(hub, "SKILL.md"), body)
	writeFile(t, filepath.Join(agent, "SKILL.md"), body)
	plan, err := PlanRemoveSkill(ScopeUser, home, "demo", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(hub); err != nil {
		t.Fatal(err)
	}
	_, err = ApplyManagePlan(plan, nil)
	if got, _ := os.ReadFile(filepath.Join(agent, "SKILL.md")); string(got) != body {
		t.Fatalf("the last copy is gone (%v)", err)
	}
}

// A failed purge must leave the record of where the skill came from.
func TestAFailedPurgeKeepsTheOrigin(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, ".agents/skills/demo/SKILL.md")
	writeFile(t, path, "---\nname: demo\n---\nv1")
	if err := RecordOrigin(LockPath(ScopeUser, home), "demo", LockEntry{Source: "a/b", SourceType: "github"}); err != nil {
		t.Fatal(err)
	}
	plan, err := PlanRemoveSkill(ScopeUser, home, "demo", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, "---\nname: demo\n---\nedited since")
	if _, err := ApplyManagePlan(plan, nil); err == nil {
		t.Error("the purge reported success")
	}
	if _, ok := ReadLock(ScopeUser, home)["demo"]; !ok {
		t.Error("the skill stays but its origin is forgotten")
	}
}

// An approval withdrawn, or a hook removed or edited, after the plan was made
// must stop the write: it would run a command nobody approves any more.
func TestAStaleHooksPlanIsRefused(t *testing.T) {
	for name, change := range map[string]func() error{
		"untrust": func() error { _, err := UntrustHook("demo"); return err },
		"remove":  func() error { return RemoveHook("demo", false) },
		"replace": func() error {
			_, err := AddHook("demo", Hook{Event: "Stop", Handler: HookHandler{Command: "echo other"}}, true, false)
			return err
		},
		"script": func() error {
			return os.WriteFile(filepath.Join(HubHookDir("demo"), "run.sh"), []byte("echo other"), 0o755)
		},
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			settings := filepath.Join(home, ".claude", "settings.json")
			writeFile(t, settings, "{}\n")
			writeFile(t, filepath.Join(HubHookDir("demo"), "run.sh"), "echo hi")
			h := Hook{Event: "Stop", Handler: HookHandler{Command: "{{hook_dir}}/run.sh"}}
			if _, err := AddHook("demo", h, false, false); err != nil {
				t.Fatal(err)
			}
			_, hash, err := DescribeHook("demo")
			if err != nil {
				t.Fatal(err)
			}
			if err := TrustHook("demo", hash); err != nil {
				t.Fatal(err)
			}
			plan, err := PlanSyncHooks(nil, ConflictSkip)
			if err != nil || len(plan.edits) == 0 {
				t.Fatalf("no plan: %v", err)
			}
			if err := change(); err != nil {
				t.Fatal(err)
			}
			if _, err := ApplyHooksPlan(plan); err == nil {
				t.Error("the stale plan was applied")
			}
			if got, _ := os.ReadFile(settings); string(got) != "{}\n" {
				t.Errorf("settings are now %s", got)
			}
		})
	}
}

func TestHooksSyncDoesNotReplaceASaveByAnotherProgram(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	settings := filepath.Join(home, ".claude", "settings.json")
	writeFile(t, settings, "{}\n")
	if _, err := AddHook("demo", Hook{Event: "Stop", Handler: HookHandler{Command: "echo hi"}}, false, false); err != nil {
		t.Fatal(err)
	}
	_, hash, err := DescribeHook("demo")
	if err != nil {
		t.Fatal(err)
	}
	if err := TrustHook("demo", hash); err != nil {
		t.Fatal(err)
	}
	plan, err := PlanSyncHooks([]AgentKind{AgentClaude}, ConflictSkip)
	if err != nil {
		t.Fatal(err)
	}
	const theirs = `{"model":"theirs"}`
	old := step
	t.Cleanup(func() { step = old })
	saves := 0
	step = func() { // the lock is saved first, then the settings
		if saves++; saves == 2 {
			writeFile(t, settings, theirs)
		}
	}
	if _, err := ApplyHooksPlan(plan); err == nil {
		t.Error("the sync reported success")
	}
	if got, _ := os.ReadFile(settings); string(got) != theirs {
		t.Errorf("settings are now %s", got)
	}
}
