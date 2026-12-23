package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// B18: `--dry-run=yes` (any value but "true") applied the change.
func TestDryRunValuesNeverWrite(t *testing.T) {
	for _, flag := range []string{"--dry-run", "--dry-run=true", "--dry-run=yes", "--dry-run=1"} {
		home := t.TempDir()
		t.Setenv("HOME", home)
		if err := Run([]string{"mcp", "add", "s", "--command", "x", flag}); err != nil {
			t.Fatal(flag, err)
		}
		if _, err := os.Stat(filepath.Join(home, ".synca/local/mcp.json")); err == nil {
			t.Errorf("%s wrote the hub", flag)
		}
	}
}

// --enabled takes an optional value. It used to swallow the next flag, so
// "--enabled --dry-run" wrote every config, and bare --enabled meant disabled.
func TestValueFlagNeverSwallowsTheNextFlag(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, c := range []struct {
		args []string
		exit int
	}{
		{[]string{"mcp", "add", "s", "--command", "/bin/echo", "--enabled", "--dry-run"}, 0},
		{[]string{"mcp", "add", "s", "--command", "/bin/echo", "--transport", "--dry-run"}, ExitUsage},
		{[]string{"mcp", "add", "s", "--command=/bin/echo", "--scope=", "--dry-run"}, ExitUsage},
	} {
		if _, err := runCLI(t, c.args...); ExitCode(err) != c.exit {
			t.Fatalf("%v: %v", c.args, err)
		}
		if entries, _ := os.ReadDir(filepath.Join(home, ".synca")); len(entries) != 0 {
			t.Fatalf("%v wrote during a dry run", c.args)
		}
	}
	if _, err := runCLI(t, "mcp", "add", "s", "--command", "/bin/echo", "--enabled", "--agents", "claude"); err != nil {
		t.Fatal(err)
	}
	out, err := runCLI(t, "mcp", "list", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, `"enabled": false`) || strings.Contains(out, `"enabled":false`) {
		t.Fatalf("bare --enabled disabled the server:\n%s", out)
	}
}

// --skill used to be glued on as "@name", which broke every source that is not
// owner/repo: Git URLs failed to clone and folders were "not found".
func TestUseSkillFlagWorksForFoldersAndGitURLs(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	repo := t.TempDir()
	for _, name := range []string{"lint", "fmt"} {
		dir := filepath.Join(repo, "skills", name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		body := "---\nname: " + name + "\ndescription: d\n---\nI am " + name + "\n"
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "x"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	for _, src := range []string{repo, "file://" + repo} {
		out, err := runCLI(t, "skills", "use", src, "--skill", "lint")
		if err != nil || !strings.Contains(out, "I am lint") {
			t.Fatalf("%s: %v\n%s", src, err, out)
		}
	}
}
