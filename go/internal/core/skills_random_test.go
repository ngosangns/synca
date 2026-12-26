package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// Long sequences over the same random layouts as the other models: the person
// writes skills, synca installs, removes, purges and syncs them, and now and
// then a run is killed. Whatever anyone wrote must stay somewhere (in place or
// in a backup) until the person replaces it or purges that skill.
func TestModelRandomSkillOperations(t *testing.T) {
	old := os.Getenv("HOME")
	defer os.Setenv("HOME", old)
	t.Setenv("XDG_STATE_HOME", "")
	rapid.Check(t, func(t *rapid.T) {
		home, g := newModelHome(t)
		defer removeModelHome(home)
		g.skills()
		trace := []string{"start:\n" + snapshot(home)}
		note := func(format string, a ...any) { trace = append(trace, fmt.Sprintf(format, a...)) }
		// bodies lists the SKILL.md texts that must survive, by skill.
		bodies := func(skill string) map[string]bool {
			out := map[string]bool{}
			for body := range contents(home) {
				if strings.HasPrefix(body, "---\nname: "+skill+"\n") {
					out[body] = true
				}
			}
			return out
		}
		kept := map[string]map[string]bool{}
		for _, s := range modelSkills {
			kept[s] = bodies(s)
		}
		version := 0
		roots := append(append([]string{}, modelHomes...), modelAgents...)
		run := func(what string, op func()) {
			at := 0
			if rapid.IntRange(0, 3).Draw(t, "kill") == 0 {
				at = rapid.IntRange(1, 30).Draw(t, "killAt")
			}
			killed := crashAt(at, op)
			step = func() {}
			note("%s (killed %t)", what, killed)
		}
		for range rapid.IntRange(2, 10).Draw(t, "steps") {
			skill := rapid.SampledFrom(modelSkills).Draw(t, "skill")
			purged := ""
			switch op := rapid.SampledFrom([]string{"write", "install", "remove", "purge", "sync", "sync", "delete"}).Draw(t, "op"); op {
			case "write", "delete":
				// The person replaces or deletes one entry: what was only there
				// is theirs to lose.
				dir := filepath.Join(home, rapid.SampledFrom(roots).Draw(t, "root"), skill)
				_ = os.RemoveAll(dir)
				if op == "write" {
					version++
					g.write(filepath.Join(dir, "SKILL.md"), fmt.Sprintf("---\nname: %s\n---\nedit %d\n", skill, version))
				}
				note("person %s %s", op, dir)
				for _, s := range modelSkills {
					kept[s] = bodies(s)
				}
				continue
			case "install":
				version++
				src := filepath.Join(home, "incoming", skill)
				g.write(filepath.Join(src, "SKILL.md"), fmt.Sprintf("---\nname: %s\n---\nincoming %d\n", skill, version))
				kept[skill] = bodies(skill)
				run("install "+skill, func() { _, _, _ = InstallSkill(modelScope, home, src, nil, false) })
			case "remove":
				run("remove "+skill, func() { _, _, _ = RemoveSkill(modelScope, home, skill, nil, false, false) })
			case "purge":
				purged = skill
				run("purge "+skill, func() { _, _, _ = RemoveSkill(modelScope, home, skill, nil, true, false) })
			case "sync":
				policy := rapid.SampledFrom([]ConflictPolicy{ConflictSkip, ConflictKeepSource, ConflictKeepTarget}).Draw(t, "policy")
				run("sync "+fmt.Sprint(policy), func() {
					plan, err := PlanSyncSkills(modelScope, home, nil, "")
					if err != nil {
						t.Fatal(err)
					}
					_, _ = ApplyPlan(plan, home, modelScope, NewDecisions(policy))
				})
			}
			for _, s := range modelSkills {
				now := bodies(s)
				if s != purged {
					for body := range kept[s] {
						if !now[body] {
							t.Fatalf("%q is gone\n%s\nend:\n%s", body, strings.Join(trace, "\n"), snapshot(home))
						}
					}
				}
				kept[s] = now
			}
		}
	})
}
