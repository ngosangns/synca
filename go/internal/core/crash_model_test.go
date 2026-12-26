package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// The same random layouts as the other properties, with the run killed before
// a random file system change and then started again. Nothing may be lost, and two
// reruns must finish the job. The
// design is formal/specs/SkillReplace.tla.
func TestModelKilledSyncLosesNothing(t *testing.T) {
	old := os.Getenv("HOME")
	defer os.Setenv("HOME", old)
	rapid.Check(t, func(t *rapid.T) {
		home, g := newModelHome(t)
		defer removeModelHome(home)
		g.skills()
		g.mcp()
		policy := rapid.SampledFrom([]ConflictPolicy{ConflictSkip, ConflictKeepSource, ConflictKeepTarget}).Draw(t, "policy")
		at := rapid.IntRange(1, 40).Draw(t, "crash before change")
		skills, servers, start := contents(home), definitions(home), snapshot(home)
		install := rapid.Bool().Draw(t, "install")
		src := filepath.Join(home, "incoming/alpha")
		if install {
			g.write(filepath.Join(src, "SKILL.md"), "---\nname: alpha\n---\nincoming\n")
			skills, start = contents(home), snapshot(home)
		}
		run := func() {
			if install {
				_, _, _ = InstallSkill(modelScope, home, src, nil, false)
				return
			}
			sp, err := PlanSyncSkills(modelScope, home, nil, "")
			if err != nil {
				t.Fatal(err)
			}
			mp, err := PlanSyncMcp(modelScope, home, nil, "")
			if err != nil {
				t.Fatal(err)
			}
			_, _ = ApplyPlan(MergePlans(sp, mp), home, modelScope, NewDecisions(policy))
		}
		check := func(when string) {
			left := contents(home)
			for body := range skills {
				// Config files are rewritten; their servers are checked below.
				if strings.HasPrefix(body, "---") && !left[body] {
					t.Fatalf("%s: skill %q is gone\nstart:\n%s\nend:\n%s", when, body, start, snapshot(home))
				}
			}
			defs := definitions(home)
			for def := range servers {
				if !defs[def] {
					t.Fatalf("%s: server %s is gone\nstart:\n%s\nend:\n%s", when, def, start, snapshot(home))
				}
			}
		}
		crashed := crashAt(at, run)
		check("after the kill")
		run()
		check("after the rerun")
		// A second rerun is part of the bound: resolving a conflict leaves an
		// exact copy in the other home for the next sync to drop, killed or not.
		run()
		once := snapshot(home)
		run()
		check("after three reruns")
		if twice := snapshot(home); crashed && once != twice {
			t.Fatalf("the reruns did not finish the job (killed before change %d)\ndiff:\n%s\nstart:\n%s", at, lineDiff(once, twice), start)
		}
	})
}
