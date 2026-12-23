package core

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestParseAgentListRejectsUnknownNames(t *testing.T) {
	got, err := ParseAgentList(" Claude, grok,")
	if err != nil || !reflect.DeepEqual(got, []AgentKind{AgentClaude, AgentGrok}) {
		t.Fatalf("%v %v", got, err)
	}
	none, err := ParseAgentList("none")
	if err != nil || none == nil || len(none) != 0 {
		t.Fatalf("none must be an empty, non-nil list: %#v %v", none, err)
	}
	for _, bad := range []string{"", " ", ",", "calude", "claude,calude", "none,claude", "pi", "all"} {
		if got, err := ParseAgentList(bad); err == nil {
			t.Errorf("%q accepted as %v", bad, got)
		}
	}
}

func TestClearProviderKeepsSkillsSyncaDoesNotOwn(t *testing.T) {
	home := realTempHome(t)
	src := filepath.Join(home, "src")
	writeSkill(t, src, "managed", "# managed")
	writeSkill(t, src, "copied", "# copied")
	for _, name := range []string{"managed", "copied"} {
		if _, _, err := InstallSkill(ScopeUser, home, filepath.Join(src, name), nil, false); err != nil {
			t.Fatal(err)
		}
	}
	root := filepath.Join(home, ".claude", "skills")
	at := func(name string) string { return filepath.Join(root, name) }

	// A second copy identical to the hub's: nothing is lost by removing it.
	if err := os.Remove(at("copied")); err != nil {
		t.Fatal(err)
	}
	writeSkill(t, root, "copied", "# copied")

	writeSkill(t, root, "mine", "# written by the user")
	mustWrite(t, at("notes.txt"), "a file of the user's")
	writeSkill(t, filepath.Join(home, "dotfiles"), "linked", "# linked")
	link := func(target, path string) {
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
	}
	link(filepath.Join(home, "dotfiles", "linked"), at("linked"))
	// The hub reaches this skill through the agent folder: it is the only copy.
	writeSkill(t, root, "only-copy", "# only here")
	if err := os.MkdirAll(filepath.Join(home, ".agents", "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	link(at("only-copy"), filepath.Join(home, ".agents", "skills", "only-copy"))
	// A dead link into a synca home is synca's leftover.
	link(filepath.Join(home, ".agents", "skills", "gone"), at("gone"))

	kept := []string{"mine", "notes.txt", "linked", "only-copy"}
	removed := []string{"managed", "copied", "gone"}
	for _, dry := range []bool{true, false} {
		log, err := ClearProvider(ScopeUser, home, "claude", dry, false)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range kept {
			if _, err := os.Lstat(at(name)); err != nil {
				t.Fatalf("dry=%v: %s was deleted: %v", dry, name, log)
			}
			if !logHas(log, "kept: "+at(name)) {
				t.Fatalf("dry=%v: %s not reported as kept: %v", dry, name, log)
			}
		}
		for _, name := range removed {
			_, err := os.Lstat(at(name))
			if dry != (err == nil) {
				t.Fatalf("dry=%v: %s exists=%v: %v", dry, name, err == nil, log)
			}
		}
	}
	for _, path := range []string{
		filepath.Join(home, ".synca", "local", "skills", "managed", "SKILL.md"),
		filepath.Join(home, ".synca", "local", "skills", "copied", "SKILL.md"),
		filepath.Join(home, ".agents", "skills", "only-copy", "SKILL.md"),
	} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestClearProviderKeepsAUsersRootLink(t *testing.T) {
	home := realTempHome(t)
	writeSkill(t, filepath.Join(home, "dotfiles"), "mine", "# mine")
	root := filepath.Join(home, ".claude", "skills")
	if err := os.MkdirAll(filepath.Dir(root), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, "dotfiles"), root); err != nil {
		t.Fatal(err)
	}
	log, err := ClearProvider(ScopeUser, home, "claude", false, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(root); err != nil || !logHas(log, "kept: "+root) {
		t.Fatalf("the user's root link: %v %v", err, log)
	}
}
