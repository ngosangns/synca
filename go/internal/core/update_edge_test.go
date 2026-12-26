package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// gitInstalled installs skills/<name> of a fresh repository through git, with a
// lock entry that points back at it, and returns the repository.
func gitInstalled(t *testing.T, scope Scope, cwd string, names ...string) string {
	t.Helper()
	t.Setenv("SYNCA_NO_REGISTRY", "1")
	files := map[string]string{}
	for _, n := range names {
		files["skills/"+n+"/SKILL.md"] = md(n, "one")
	}
	repo := gitRepo(t, files)
	spec := SourceSpec{URL: repoURL(repo), Source: "o/r", Type: "git"}
	r, err := CloneRepo(spec.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Cleanup()
	for _, n := range names {
		dir := filepath.Join(r.Root, "skills", n)
		plan, err := PlanInstallSkill(scope, cwd, dir, nil, r.originOf(spec, dir))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ApplyManagePlan(plan, nil); err != nil {
			t.Fatal(err)
		}
	}
	return repo
}

func installedText(t *testing.T, scope Scope, cwd, name string) string {
	t.Helper()
	return readFile(t, filepath.Join(InstalledSkillsDir(scope, cwd), name, "SKILL.md"))
}

// A skill the source no longer has, or has under another name, is left as it is:
// update must never empty or replace it.
func TestUpdateLeavesASkillItsSourceDroppedOrRenamed(t *testing.T) {
	home := realTempHome(t)
	repo := gitInstalled(t, ScopeUser, home, "dropped", "renamed", "moved")
	before := installedText(t, ScopeUser, home, "dropped")

	if err := os.RemoveAll(filepath.Join(repo, "skills/dropped")); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(repo, "skills/renamed/SKILL.md"), md("other-name", "two"))
	if err := os.MkdirAll(filepath.Join(repo, "tools"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(repo, "skills/moved"), filepath.Join(repo, "tools/moved")); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(repo, "tools/moved/SKILL.md"), md("moved", "two"))
	gitCommit(t, repo, "change")

	plan, _, err := PlanUpdateSkills(ScopeUser, home, nil, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"skipped: dropped (no longer in o/r)",
		"skipped: renamed (the upstream skill is now named other-name)",
		"update: moved",
	} {
		if !notesHave(plan.Notes, want) {
			t.Errorf("missing %q in %v", want, plan.Notes)
		}
	}
	if installedText(t, ScopeUser, home, "dropped") != before || !strings.Contains(installedText(t, ScopeUser, home, "renamed"), "one") {
		t.Error("a skipped skill was changed")
	}
	if !strings.Contains(installedText(t, ScopeUser, home, "moved"), "two") {
		t.Error("a moved skill was not updated")
	}
	if got := ReadLock(ScopeUser, home)["moved"].SkillPath; got != "tools/moved/SKILL.md" {
		t.Errorf("lock still points at %s", got)
	}
}

// Updating a skill the person edited replaces it, and their text is in a backup.
func TestUpdateBacksUpALocalEdit(t *testing.T) {
	home := realTempHome(t)
	repo := gitInstalled(t, ScopeUser, home, "alpha")
	mine := md("alpha", "my own edit")
	mustWrite(t, filepath.Join(home, ".agents/skills/alpha/SKILL.md"), mine)
	mustWrite(t, filepath.Join(repo, "skills/alpha/SKILL.md"), md("alpha", "two"))
	gitCommit(t, repo, "change")

	if _, _, err := PlanUpdateSkills(ScopeUser, home, nil, nil, true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(installedText(t, ScopeUser, home, "alpha"), "two") {
		t.Fatal("not updated")
	}
	if !backupsHold(mine) {
		t.Error("the local edit is in no backup")
	}
}

// A source that cannot be reached changes nothing and says which skill was not checked.
func TestUpdateAndRestoreWithAnUnreachableSource(t *testing.T) {
	home := realTempHome(t)
	repo := gitInstalled(t, ScopeUser, home, "alpha")
	before := installedText(t, ScopeUser, home, "alpha")
	if err := os.RemoveAll(repo); err != nil {
		t.Fatal(err)
	}
	plan, _, err := PlanUpdateSkills(ScopeUser, home, nil, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if !notesHave(plan.Notes, "skipped: alpha (could not fetch o/r)") || installedText(t, ScopeUser, home, "alpha") != before {
		t.Errorf("update: %v", plan.Notes)
	}
	if err := os.RemoveAll(filepath.Join(home, ".agents/skills/alpha")); err != nil {
		t.Fatal(err)
	}
	plan, _, err = PlanRestoreSkills(ScopeUser, home, nil, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if !notesHave(plan.Notes, "skipped: alpha (could not fetch o/r)") || len(plan.Actions) != 0 {
		t.Errorf("restore: %v", plan.Notes)
	}
}

// Lock entries written by other tools or older versions that cannot be fetched
// are reported one by one, and the rest of the run goes on.
func TestUpdateAndRestoreSkipLockEntriesTheyCannotUse(t *testing.T) {
	home := realTempHome(t)
	repo := gitInstalled(t, ScopeUser, home, "good")
	lock := LockPath(ScopeUser, home)
	entries := map[string]LockEntry{
		"noversion": {Source: "o/r", SourceType: "git", SourceURL: repoURL(repo), SkillPath: "skills/noversion/SKILL.md"},
		"website":   {Source: "example.com", SourceType: "well-known", FolderHash: "x"},
		"nourl":     {Source: "o/r", SourceType: "git", SkillPath: "skills/nourl/SKILL.md", FolderHash: "x"},
		"vanished":  {Source: "o/r", SourceType: "git", SourceURL: repoURL(repo), SkillPath: "skills/vanished/SKILL.md", FolderHash: "x"},
	}
	for name, e := range entries {
		if err := RecordOrigin(lock, name, e); err != nil {
			t.Fatal(err)
		}
	}
	plan, _, err := PlanRestoreSkills(ScopeUser, home, nil, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"present: good",
		"skipped: website (well-known sources cannot be restored)",
		"skipped: nourl (the lock file has no URL)",
		"skipped: vanished (no longer in o/r)",
	} {
		if !notesHave(plan.Notes, want) {
			t.Errorf("restore: missing %q in %v", want, plan.Notes)
		}
	}

	plan, _, err = PlanUpdateSkills(ScopeUser, home, nil, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if !notesHave(plan.Notes, "skipped: website (not installed; run skills restore)") {
		t.Errorf("update: %v", plan.Notes)
	}
	for _, name := range []string{"noversion", "website"} {
		writeSkill(t, filepath.Join(home, ".agents/skills"), name, "# local")
	}
	plan, _, err = PlanUpdateSkills(ScopeUser, home, nil, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"skipped: noversion (the lock file has no version to compare)",
		"skipped: website (well-known sources cannot be checked)",
		"up to date: good",
	} {
		if !notesHave(plan.Notes, want) {
			t.Errorf("update: missing %q in %v", want, plan.Notes)
		}
	}
	if len(plan.Actions) != 0 {
		t.Errorf("actions %+v", plan.Actions)
	}
}

// A project lock records a content hash, not a tree id: an unchanged source is
// up to date and a changed one is updated.
func TestUpdateProjectScopeComparesContent(t *testing.T) {
	home := realTempHome(t)
	proj := filepath.Join(home, "proj")
	mustMkdir(t, filepath.Join(proj, ".git"))
	repo := gitInstalled(t, ScopeProject, proj, "alpha")
	plan, _, err := PlanUpdateSkills(ScopeProject, proj, nil, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if !notesHave(plan.Notes, "up to date: alpha") {
		t.Fatalf("unchanged: %v", plan.Notes)
	}
	mustWrite(t, filepath.Join(repo, "skills/alpha/SKILL.md"), md("alpha", "two"))
	gitCommit(t, repo, "change")
	plan, _, err = PlanUpdateSkills(ScopeProject, proj, nil, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if !notesHave(plan.Notes, "update: alpha") || !strings.Contains(installedText(t, ScopeProject, proj, "alpha"), "two") {
		t.Errorf("changed: %v", plan.Notes)
	}
	if _, err := os.Stat(filepath.Join(home, ".agents/skills/alpha")); err == nil {
		t.Error("a project update wrote into the user store")
	}
}

// Outside a Git checkout there is no project to write into, so every command
// that would says so instead of falling back to the current folder.
func TestProjectScopeNeedsAProject(t *testing.T) {
	home := realTempHome(t)
	outside := filepath.Join(home, "plain")
	mustMkdir(t, outside)
	writeSkill(t, outside, "s", "# s")
	calls := map[string]func() error{
		"update":      func() error { _, _, err := PlanUpdateSkills(ScopeProject, outside, nil, nil, true); return err },
		"restore":     func() error { _, _, err := PlanRestoreSkills(ScopeProject, outside, nil, nil, true); return err },
		"sync skills": func() error { _, err := PlanSyncSkills(ScopeProject, outside, nil, ""); return err },
		"sync mcp":    func() error { _, err := PlanSyncMcp(ScopeProject, outside, nil, ""); return err },
		"install": func() error {
			_, err := PlanInstallSkill(ScopeProject, outside, filepath.Join(outside, "s"), nil, nil)
			return err
		},
		"remove": func() error { _, err := PlanRemoveSkill(ScopeProject, outside, "s", nil, true); return err },
		"add mcp": func() error {
			_, err := PlanAddMcp(ScopeProject, outside, "x", &McpNormalized{Command: []string{"c"}}, nil)
			return err
		},
		"remove mcp": func() error { _, err := PlanRemoveMcp(ScopeProject, outside, "x", nil, true); return err },
	}
	for name, call := range calls {
		if err := call(); err == nil || !strings.Contains(err.Error(), "project") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 1 {
		t.Errorf("wrote into the folder: %v", entries)
	}
}
