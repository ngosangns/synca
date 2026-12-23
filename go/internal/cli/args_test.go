package cli

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func homeFiles(t *testing.T, home string) []string {
	t.Helper()
	var files []string
	if err := filepath.WalkDir(home, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files = append(files, path)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return files
}

// "-agents claude" was read as two ignored arguments, so the command applied to
// every agent. Every command refuses what it does not understand.
func TestBadArgumentsExit2AndWriteNothing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", "")
	lines := []string{
		"mcp add s --command /bin/echo -agents claude",
		"mcp add s --command /bin/echo -agents=claude",
		"mcp add s --command /bin/echo —agents claude",
		"mcp add s --command /bin/echo --agent claude",
		"mcp add s --command /bin/echo --dryrun",
		"mcp add s --command /bin/echo -dry-run",
		"mcp add s --command /bin/echo -n",
		"mcp add s --command /bin/echo -- --dry-run",
		"mcp add s extra --command /bin/echo",
		"mcp add s --command /bin/echo --dry-run false",
		"mcp add s --command /bin/echo --dry-run=ture",
		"mcp add s --command /bin/echo --enabled=maybe",
		"mcp add s --command /bin/echo --scope",
		"mcp add s --command /bin/echo --scope=",
		"mcp add s --command /bin/echo --cwd -agents",
		"mcp add s --command /bin/echo --agents claude --agents grok",
		"mcp add s --command /bin/echo --purge",
		"mcp add s --command /bin/echo --log-file --dry-run",
		"mcp add s --command /bin/echo --debug=perhaps",
		"mcp add s --command /bin/echo ---json",
		"sync all -dry-run",
		"sync all claude",
		"sync skills my-skill",
		"sync mcp --key=",
		"sync hooks extra",
		"sync hooks --update",
		"sync hooks --no-registry",
		"sync mcp --no-hooks",
		"skills list extra",
		"skills install a b",
		"skills remove a b",
		"skills remove a -purge",
		"skills search x -limit 2",
		"skills update -dry-run",
		"skills init a b",
		"mcp list extra",
		"mcp remove a b",
		"mcp export extra",
		"mcp import a b",
		"hooks list extra",
		"hooks add a b --event Stop --command x",
		"hooks remove a b",
		"hooks trust a b",
		"hooks trust a --yes",
		"provider clear claude grok --yes",
		"provider clear claude --yes -dry-run",
		"providers list extra",
		"doctor claude",
		"doctor -json",
		"skill install -dest x",
		"skill check extra",
		"update now",
		"update -check",
		"version extra",
		"schema mcp list extra",
		"help extra",
		"--version extra",
		"-V -json",
	}
	for _, line := range lines {
		_, err := runCLI(t, strings.Fields(line)...)
		if ExitCode(err) != ExitUsage {
			t.Errorf("%s: exit %d (%v), want 2", line, ExitCode(err), err)
		}
		if files := homeFiles(t, home); len(files) != 0 {
			t.Fatalf("%s wrote %v", line, files)
		}
	}
}

func TestGoodArgumentForms(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, args := range [][]string{
		{"mcp", "add", "s", "--command=/bin/echo -n", "--env", "A=1", "--env=B=-x", "--enabled", "false", "--dry-run", "--dry-run"},
		{"mcp", "add", "--command", "/bin/echo", "s", "--agents=claude", "--dry-run=1", "--json"},
		{"hooks", "add", "h", "--event", "Stop", "--command", "true", "--description=", "--scope", "user", "--dry-run"},
		{"--debug=false", "doctor", "--json"},
		{"schema", "mcp", "list"},
		{"mcp", "add", "-agents", "--help"},
	} {
		if _, err := runCLI(t, args...); ExitCode(err) == ExitUsage {
			t.Errorf("%v: %v", args, err)
		}
	}
	if _, err := os.Stat(filepath.Join(home, ".synca/local/mcp.json")); err == nil {
		t.Error("a dry run wrote the hub")
	}
}

// Every flag the catalog names is either a switch or takes a value, and every
// command that takes arguments says how many.
func TestCatalogCommandsAreCheckable(t *testing.T) {
	for _, spec := range commandSpecs() {
		path, flags, _, ok := commandArgs(strings.Fields(spec.path))
		if !ok || path != spec.path || len(flags) < len(spec.flags) {
			t.Errorf("%s resolves to %q", spec.path, path)
		}
	}
}
