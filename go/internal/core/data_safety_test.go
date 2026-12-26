package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// With nowhere to put a backup, synca overwrites nothing: no config write, no
// skill replacement, no removal of a server.
func TestNothingIsOverwrittenWithoutABackup(t *testing.T) {
	home := realTempHome(t)
	mustWrite(t, filepath.Join(home, ".local/state/synca"), "not a folder")

	url := "https://mcp.example.com"
	norm := &McpNormalized{Transport: "http", URL: &url}
	configs := []struct {
		path  string
		agent AgentKind
		body  string
	}{
		{filepath.Join(home, ".cursor/mcp.json"), AgentCursor, `{"mcpServers":{"mine":{"command":"x"}}}`},
		{filepath.Join(home, ".grok/config.toml"), AgentGrok, "[mcp_servers.mine]\ncommand = \"x\"\n"},
		{filepath.Join(home, ".config/opencode/opencode.json"), AgentOpenCode, `{"mcp":{"mine":{"type":"local","command":["x"]}}}`},
	}
	for _, c := range configs {
		mustWrite(t, c.path, c.body)
		if err := WriteMcpToAgent(c.path, c.agent, "new", norm); err == nil {
			t.Errorf("%s: written without a backup", c.agent)
		}
		if err := removeMcpFromAgent(c.path, c.agent.String(), "mine"); err == nil {
			t.Errorf("%s: a server removed without a backup", c.agent)
		}
		if got := readFile(t, c.path); got != c.body {
			t.Errorf("%s changed: %s", c.agent, got)
		}
	}

	src, dst := filepath.Join(home, "src"), filepath.Join(home, "dst")
	writeSkill(t, src, "s", "# new")
	writeSkill(t, dst, "s", "# only copy")
	mine := readFile(t, filepath.Join(dst, "s/SKILL.md"))
	if err := replaceDirWithCopy(filepath.Join(src, "s"), filepath.Join(dst, "s"), false); err == nil {
		t.Error("skill folder replaced without a backup")
	}
	var log []string
	if err := replaceWithSymlink(filepath.Join(dst, "s"), filepath.Join(src, "s"), "grok", &log); err == nil {
		t.Error("skill folder replaced by a link without a backup")
	}
	if got := readFile(t, filepath.Join(dst, "s/SKILL.md")); got != mine {
		t.Errorf("skill changed: %s", got)
	}
	if left, _ := os.ReadDir(dst); len(left) != 1 {
		t.Errorf("staging folders left behind: %v", left)
	}
}

// A config synca cannot read as the shape it expects is refused, never rewritten.
func TestAConfigOfAnotherShapeIsRefused(t *testing.T) {
	home := realTempHome(t)
	url := "https://mcp.example.com"
	norm := &McpNormalized{Transport: "http", URL: &url}
	for name, c := range map[string]struct {
		agent AgentKind
		file  string
		body  string
	}{
		"array":            {AgentCursor, "a.json", `[1,2]`},
		"trailing garbage": {AgentCursor, "b.json", `{"mcpServers":{}} x`},
		"servers is list":  {AgentCursor, "c.json", `{"mcpServers":[]}`},
		"mcp is a string":  {AgentOpenCode, "d.json", `{"mcp":"off"}`},
		"broken toml":      {AgentGrok, "e.toml", "[mcp_servers\n"},
	} {
		path := filepath.Join(home, c.file)
		mustWrite(t, path, c.body)
		if err := WriteMcpToAgent(path, c.agent, "new", norm); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if got := readFile(t, path); got != c.body {
			t.Errorf("%s: rewritten to %s", name, got)
		}
	}
	// A null or empty document holds nothing to lose.
	for _, body := range []string{"null", "  \n"} {
		path := filepath.Join(home, "empty.json")
		mustWrite(t, path, body)
		if err := WriteMcpToAgent(path, AgentCursor, "new", norm); err != nil {
			t.Fatalf("%q: %v", body, err)
		}
		if _, ok := readJSON(t, path)["mcpServers"].(map[string]any)["new"]; !ok {
			t.Errorf("%q: server missing", body)
		}
	}
}

// Env values and headers already in an agent's config survive a write that does
// not carry them, whether that write carries others or none.
func TestExistingSecretsSurviveAPartialWrite(t *testing.T) {
	for _, incoming := range []any{map[string]any{"NEW": "n", "KEPT": "changed"}, map[string]string{"NEW": "n", "KEPT": "changed"}, nil} {
		old := map[string]any{"env": map[string]any{"SECRET": "s", "KEPT": "old"}, "headers": map[string]any{"SECRET": "s", "KEPT": "old"}}
		obj := map[string]any{}
		if incoming != nil {
			obj["env"], obj["headers"] = incoming, incoming
		}
		mergeEnv(obj, old)
		mergeHeaders(obj, old)
		for _, field := range []string{"env", "headers"} {
			got, _ := obj[field].(map[string]any)
			want := "changed"
			if incoming == nil {
				want = "old"
			}
			if got["SECRET"] != "s" || got["KEPT"] != want {
				t.Errorf("%s with %v: %v", field, incoming, got)
			}
		}
	}
}

// provider clear removes a whole-folder link synca made without touching the
// store behind it, and keeps a copy another agent's link points at.
func TestClearProviderRootLinkAndNeededCopies(t *testing.T) {
	home := realTempHome(t)
	store := filepath.Join(home, ".agents/skills")
	writeSkill(t, store, "alpha", "# a")
	root := filepath.Join(home, ".claude/skills")
	mustMkdir(t, filepath.Dir(root))
	if err := os.Symlink(store, root); err != nil {
		t.Fatal(err)
	}
	log, err := ClearProvider(ScopeUser, home, "claude", false, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(root); !os.IsNotExist(err) {
		t.Errorf("link kept: %v", log)
	}
	if _, err := os.Stat(filepath.Join(store, "alpha/SKILL.md")); err != nil {
		t.Fatal("the store was emptied through the link")
	}

	// Cursor links to the copy inside Claude's folder: clearing Claude keeps it.
	copyOf := filepath.Join(root, "alpha")
	if err := CopyDirRecursive(filepath.Join(store, "alpha"), copyOf); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(home, ".cursor/skills/alpha")
	mustMkdir(t, filepath.Dir(other))
	if err := os.Symlink(copyOf, other); err != nil {
		t.Fatal(err)
	}
	log, err = ClearProvider(ScopeUser, home, "claude", false, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(other, "SKILL.md")); err != nil || !strings.Contains(strings.Join(log, "\n"), "is what") {
		t.Errorf("cursor lost its skill: %v %v", err, log)
	}
}

// A link the person pointed somewhere else stays: only a conflict they resolve
// replaces it.
func TestALinkToSomethingElseIsKept(t *testing.T) {
	home := realTempHome(t)
	writeSkill(t, filepath.Join(home, "store"), "s", "# synca's")
	writeSkill(t, filepath.Join(home, "mine"), "s", "# my fork")
	link := filepath.Join(home, ".claude/skills/s")
	mustMkdir(t, filepath.Dir(link))
	if err := os.Symlink(filepath.Join(home, "mine/s"), link); err != nil {
		t.Fatal(err)
	}
	var log []string
	if err := ForceSymlink(link, filepath.Join(home, "store/s"), "claude", &log); err != nil {
		t.Fatal(err)
	}
	if dest, _ := os.Readlink(link); dest != filepath.Join(home, "mine/s") {
		t.Errorf("retargeted to %s: %v", dest, log)
	}
}

// On a file system that ignores letter case, the folder to link may be the only
// copy under another spelling. It is never moved aside.
func TestAnotherSpellingOfTheTargetIsNotReplaced(t *testing.T) {
	home := realTempHome(t)
	writeSkill(t, filepath.Join(home, "skills"), "Mine", "# only copy")
	target := filepath.Join(home, "skills/Mine")
	link := filepath.Join(home, "skills/mine")
	if !sameFile(link, target) {
		t.Skip("this file system tells the two names apart")
	}
	var log []string
	if err := replaceWithSymlink(link, target, "claude", &log); err != nil {
		t.Fatal(err)
	}
	st, err := os.Lstat(target)
	if err != nil || !st.IsDir() {
		t.Fatalf("the folder is gone: %v %v", err, log)
	}
}
