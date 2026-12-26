package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The layout TestModelKilledSyncLosesNothing once failed on, kept as a fixed
// example. Two store folders and several agent folders call themselves alpha,
// under the folder names alpha and beta.
func settleLayout(t *testing.T) string {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", base)
	t.Setenv("XDG_STATE_HOME", "")
	home := filepath.Join(base, "project")
	if err := os.MkdirAll(filepath.Join(home, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	g := layoutGen{home: home}
	at := func(p string) string { return filepath.Join(home, p) }
	g.write(at("dev/alpha/SKILL.md"), "---\nname: alpha\n---\nv1\n")
	g.write(at("dev/alpha/wip.txt"), "work in progress")
	g.write(at(".synca/local/skills/alpha/SKILL.md"), "---\nname: alpha\n---\nv2\n")
	g.link(at("dev/alpha"), at(".synca/local/skills/beta"))
	g.link(at("dev/alpha"), at(".agents/skills/alpha"))
	g.link(at("dev/alpha"), at(".claude/skills/beta"))
	g.link(at(".agents/skills/alpha"), at(".cursor/skills/alpha"))
	g.link(at(".agents/skills/beta"), at(".cursor/skills/beta"))
	g.link(at(".agents/skills/alpha"), at(".grok/skills/alpha"))
	return home
}

func TestAKilledSyncOfTheExampleSettles(t *testing.T) {
	// The store keeps its own alpha, or takes the copy that differs from it.
	for policy, kept := range map[ConflictPolicy]string{ConflictSkip: "v2", ConflictKeepSource: "v2", ConflictKeepTarget: "v1"} {
		for at := 0; at <= 40; at++ {
			home := settleLayout(t)
			run := func() {
				plan, err := PlanSyncSkills(ScopeProject, home, nil, "")
				if err != nil {
					t.Fatal(err)
				}
				if _, err := ApplyPlan(plan, home, ScopeProject, NewDecisions(policy)); err != nil {
					t.Fatal(err)
				}
			}
			before := contents(home)
			if at > 0 && !crashAt(at, run) {
				break
			}
			run()
			// One run links every agent by the skill's name, under a conflict too.
			if policy != ConflictSkip {
				if _, err := os.Stat(filepath.Join(home, ".claude/skills/alpha/SKILL.md")); err != nil {
					t.Fatalf("%v, killed before change %d: claude lacks alpha after one rerun: %v", policy, at, err)
				}
			}
			run()
			once := snapshot(home)
			run()
			if twice := snapshot(home); once != twice {
				t.Fatalf("%v, killed before change %d: the reruns did not finish\n%s", policy, at, lineDiff(once, twice))
			}
			body, err := os.ReadFile(filepath.Join(home, ".synca/local/skills/alpha/SKILL.md"))
			if err != nil || !strings.HasSuffix(string(body), kept+"\n") {
				t.Fatalf("%v, killed before change %d: the store holds %q, want %s (%v)", policy, at, body, kept, err)
			}
			left := contents(home)
			for text := range before {
				if !left[text] && !backedUp(t, text) {
					t.Fatalf("%v, killed before change %d: %q is gone", policy, at, text)
				}
			}
		}
	}
}

// backedUp reports whether synca's backups hold a file with this content.
func backedUp(t *testing.T, text string) bool {
	found := false
	_ = filepath.WalkDir(HooksStateDir(), func(p string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			b, _ := os.ReadFile(p)
			found = found || string(b) == text
		}
		return nil
	})
	return found
}

// A killed run can leave the link it had set aside. Nobody uses it, so it must
// not keep the other version alive: the conflict would stay, and a later
// keep-target would take that version over the one the user kept.
func TestALeftoverLinkDoesNotKeepTheOtherVersion(t *testing.T) {
	home := settleLayout(t)
	at := func(p string) string { return filepath.Join(home, p) }
	layoutGen{home: home}.link(at(".agents/skills/alpha"), at(".grok/skills/alpha.synca-old-1-1"))
	plan, err := PlanSyncSkills(ScopeProject, home, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyPlan(plan, home, ScopeProject, NewDecisions(ConflictKeepSource)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(at(".agents/skills/alpha")); !os.IsNotExist(err) {
		t.Errorf("the other version is still there: %v", err)
	}
	for _, s := range ScanSkills(ScopeProject, home) {
		if s.Mismatch {
			t.Errorf("%s still conflicts", s.Key)
		}
	}
}
