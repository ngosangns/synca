package core

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A repository can hold a link where a skill folder should be. Following it
// would install a folder of this computer as if it came from the repository.
func TestClonedSkillFolderCannotBeALinkOutOfTheClone(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SYNCA_NO_REGISTRY", "1")
	private := filepath.Join(t.TempDir(), "private")
	writeFile(t, filepath.Join(private, "SKILL.md"), "---\nname: private\n---\nmine")
	repo := filepath.Join(t.TempDir(), "evil.git")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(private, filepath.Join(repo, "tool")); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q"}, {"add", "."},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "commit", "-qm", "x"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	// A lock file comes with a project, so its paths are not trusted either.
	for _, path := range []string{"tool/SKILL.md", "../../../../../../../../../../.." + private + "/SKILL.md"} {
		lock := `{"version":3,"skills":{"private":{"source":"x","sourceType":"git","sourceUrl":"file://` + repo +
			`","skillPath":"` + path + `","skillFolderHash":"` + strings.Repeat("0", 40) + `"}}}`
		writeFile(t, LockPath(ScopeUser, ""), lock)
		plan, _, err := PlanRestoreSkills(ScopeUser, "", nil, nil, false)
		if err != nil || len(plan.Actions) != 0 {
			t.Errorf("restore of %s: %v, %+v", path, err, plan.Actions)
		}
		installed := filepath.Join(InstalledSkillsDir(ScopeUser, ""), "private")
		writeFile(t, filepath.Join(installed, "SKILL.md"), "---\nname: private\n---\nold")
		plan, _, err = PlanUpdateSkills(ScopeUser, "", nil, nil, false)
		if err != nil || len(plan.Actions) != 0 {
			t.Errorf("update of %s: %v, %+v", path, err, plan.Actions)
		}
		if err := os.RemoveAll(installed); err != nil {
			t.Fatal(err)
		}
	}
	res, err := ResolveSkillSource("file://" + repo)
	if err == nil {
		res.Cleanup()
		t.Fatalf("the clone resolved to %s", res.Dir)
	}
}
