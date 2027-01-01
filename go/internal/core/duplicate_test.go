package core

import (
	"os"
	"path/filepath"
	"testing"
)

// plannedLinkAgents collects the agents a sync plan links one skill into.
func plannedLinkAgents(plan *SyncPlan, key string) map[string]bool {
	out := map[string]bool{}
	for _, a := range plan.Actions {
		if a.Kind == "symlink_skill" && a.SkillKey == key {
			out[a.Agent] = true
		}
	}
	return out
}

func recordRemote(t *testing.T, home, key string) {
	t.Helper()
	if err := RecordOrigin(LockPath(ScopeUser, home), key, LockEntry{Source: "o/r", SourceType: "github"}); err != nil {
		t.Fatal(err)
	}
}

func TestSyncSkipsHubReadersForHubSkills(t *testing.T) {
	home := realTempHome(t)
	writeSkill(t, filepath.Join(home, ".agents", "skills"), "alpha", "hub copy")
	recordRemote(t, home, "alpha")

	plan, err := PlanSyncSkills(ScopeUser, home, nil, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	got := plannedLinkAgents(plan, "alpha")
	// Cursor and OpenCode read .agents/skills themselves; linking their own
	// folders would load alpha twice.
	for _, reader := range []string{"cursor", "opencode"} {
		if got[reader] {
			t.Errorf("plan links hub reader %s: %v", reader, got)
		}
	}
	for _, want := range []string{"claude", "grok", "devin", "kiro"} {
		if !got[want] {
			t.Errorf("plan misses %s: %v", want, got)
		}
	}
}

func TestSyncStillLinksHubReadersForLocalSkills(t *testing.T) {
	home := realTempHome(t)
	writeSkill(t, filepath.Join(home, ".synca", "local", "skills"), "beta", "local skill")

	plan, err := PlanSyncSkills(ScopeUser, home, nil, "beta")
	if err != nil {
		t.Fatal(err)
	}
	got := plannedLinkAgents(plan, "beta")
	// A local skill is not served by the hub, so a hub reader still needs its
	// own link.
	for _, want := range []string{"cursor", "opencode", "claude"} {
		if !got[want] {
			t.Errorf("plan misses %s for a local skill: %v", want, got)
		}
	}
}

func TestInstallSkipsHubReadersForRemoteSkill(t *testing.T) {
	home := realTempHome(t)
	source := filepath.Join(home, "src", "alpha")
	writeSkill(t, filepath.Join(home, "src"), "alpha", "remote skill")
	origin := &LockEntry{Source: "o/r", SourceType: "github"}

	plan, err := PlanInstallSkill(ScopeUser, home, source, nil, origin)
	if err != nil {
		t.Fatal(err)
	}
	agents := map[string]bool{}
	for _, a := range plan.Actions {
		if a.Kind == "symlink_skill" {
			agents[a.Agent] = true
		}
	}
	if agents["cursor"] || agents["opencode"] {
		t.Errorf("install links hub readers: %v", agents)
	}
	if !agents["claude"] {
		t.Errorf("install misses claude: %v", agents)
	}
}

func TestInstallStillLinksHubReadersForLocalSkill(t *testing.T) {
	home := realTempHome(t)
	source := filepath.Join(home, "src", "beta")
	writeSkill(t, filepath.Join(home, "src"), "beta", "local skill")

	plan, err := PlanInstallSkill(ScopeUser, home, source, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	agents := map[string]bool{}
	for _, a := range plan.Actions {
		if a.Kind == "symlink_skill" {
			agents[a.Agent] = true
		}
	}
	if !agents["cursor"] || !agents["opencode"] {
		t.Errorf("install misses hub readers for a local skill: %v", agents)
	}
}

func TestDoctorReportsDuplicates(t *testing.T) {
	home := realTempHome(t)
	hub := filepath.Join(home, ".agents", "skills")
	writeSkill(t, hub, "alpha", "hub copy")
	recordRemote(t, home, "alpha")
	// beta has no lock record, so its canonical home is the local one; both
	// the hub and Cursor hold a copy of it.
	writeSkill(t, hub, "beta", "copied skill")
	writeSkill(t, filepath.Join(home, ".cursor", "skills"), "beta", "copied skill")
	// A skill only Cursor has: not a duplicate.
	writeSkill(t, filepath.Join(home, ".cursor", "skills"), "cursor-only", "own skill")

	zcode := filepath.Join(home, ".zcode", "skills")
	mustMkdir(t, zcode)
	if err := os.Symlink(filepath.Join(hub, "alpha"), filepath.Join(zcode, "alpha")); err != nil {
		t.Fatal(err)
	}
	opencode := filepath.Join(home, ".config", "opencode", "skills")
	mustMkdir(t, opencode)
	if err := os.Symlink(filepath.Join(hub, "alpha"), filepath.Join(opencode, "alpha")); err != nil {
		t.Fatal(err)
	}
	// Claude is not a hub reader, so its empty folder misses the hub skills.
	mustMkdir(t, filepath.Join(home, ".claude", "skills"))

	report, err := Doctor(ScopeUser, home, nil)
	if err != nil {
		t.Fatal(err)
	}
	type key struct{ agent, skill string }
	got := map[key]DuplicateIssue{}
	for _, d := range report.Duplicates {
		got[key{d.Agent, d.Skill}] = d
	}
	for _, want := range []key{{"zcode", "alpha"}, {"opencode", "alpha"}, {"cursor", "beta"}} {
		if _, ok := got[want]; !ok {
			t.Errorf("doctor misses duplicate %v: %+v", want, report.Duplicates)
		}
	}
	if _, ok := got[key{"cursor", "cursor-only"}]; ok {
		t.Error("doctor reports a Cursor-only skill as a duplicate")
	}
	if _, ok := got[key{"cursor", "alpha"}]; ok {
		t.Error("doctor reports the hub reader link Cursor does not have")
	}
	if d, ok := got[key{"cursor", "beta"}]; ok && len(d.Reason) == 0 {
		t.Error("duplicate without a reason")
	}
	for _, m := range report.Missing {
		if m.Agent == "cursor" || m.Agent == "opencode" {
			t.Errorf("doctor wants a link a hub reader does not need: %+v", m)
		}
	}
	hasClaude := false
	for _, m := range report.Missing {
		if m.Agent == "claude" && m.Skill == "alpha" {
			hasClaude = true
		}
	}
	if !hasClaude {
		t.Errorf("doctor misses claude's missing link: %+v", report.Missing)
	}
	if report.OK {
		t.Error("doctor reports ok with duplicates present")
	}
}

func TestDuplicateIssueUnderHubLinkTarget(t *testing.T) {
	home := realTempHome(t)
	hub := filepath.Join(home, ".agents", "skills")
	writeSkill(t, hub, "alpha", "hub copy")
	writeSkill(t, filepath.Join(home, ".zcode", "skills"), "own", "zcode only")

	report, err := Doctor(ScopeUser, home, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Duplicates) != 0 {
		t.Errorf("a link outside the hub or a folder-only skill is not a duplicate: %+v", report.Duplicates)
	}
	if !report.OK {
		t.Errorf("clean home is not ok: %+v", report)
	}
}
