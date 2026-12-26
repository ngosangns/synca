package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A downloaded skill must not be able to reach outside its own folder. Each
// link below looks in-tree when its target is only read as text: "d" is the
// skill folder itself, so "d/.." is the folder above it.
func TestDownloadedSkillLinksCannotLeaveTheSkill(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "download", "skill")
	writeFile(t, filepath.Join(src, "SKILL.md"), "x")
	writeFile(t, filepath.Join(src, "sub", "real.md"), "inside")
	for name, target := range map[string]string{
		"d":    ".",
		"one":  "d/../secret",
		"deep": "d/../d/../secret",
		"D":    "",
		"ok":   "sub/real.md",
		"dir":  "sub",
	} {
		if target == "" {
			continue
		}
		if err := os.Symlink(target, filepath.Join(src, name)); err != nil {
			t.Fatal(err)
		}
	}
	dst := filepath.Join(root, "store", "skills", "skill")
	writeFile(t, filepath.Join(root, "store", "skills", "secret"), "not the skill's")
	writeFile(t, filepath.Join(root, "store", "secret"), "not the skill's")

	if err := replaceDirWithCopy(src, dst, false); err != nil {
		t.Fatal(err)
	}

	real, err := filepath.EvalSymlinks(dst)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dst)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		got, err := filepath.EvalSymlinks(filepath.Join(dst, e.Name()))
		if err != nil {
			continue
		}
		if got != real && !strings.HasPrefix(got, real+string(filepath.Separator)) {
			t.Errorf("%s leaves the skill: %s", e.Name(), got)
		}
	}
	for _, keep := range []string{"d", "ok", "dir"} {
		if _, err := os.Lstat(filepath.Join(dst, keep)); err != nil {
			t.Errorf("harmless link %s was dropped: %v", keep, err)
		}
	}
}
