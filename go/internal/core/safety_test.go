package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

func content(p string) string { b, _ := os.ReadFile(p); return string(b) }

func syncSkills(t *testing.T, home string, filter []AgentKind, d *ConflictDecisions) {
	t.Helper()
	plan, err := PlanSyncSkills(ScopeUser, home, filter, "")
	if err != nil {
		t.Fatal(err)
	}
	if d == nil {
		d = NewDecisions(ConflictSkip)
	}
	if _, err := ApplyPlan(plan, home, ScopeUser, d); err != nil {
		t.Fatal(err)
	}
}

func syncMcp(t *testing.T, home string, d *ConflictDecisions) {
	t.Helper()
	plan, err := PlanSyncMcp(ScopeUser, home, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if d == nil {
		d = NewDecisions(ConflictSkip)
	}
	if _, err := ApplyPlan(plan, home, ScopeUser, d); err != nil {
		t.Fatal(err)
	}
}

// B1: `skills install` deleted an agent's own, different skill of the same name.
func TestInstallKeepsAgentsOwnSkill(t *testing.T) {
	home := realTempHome(t)
	src := filepath.Join(home, "src")
	writeSkill(t, src, "demo", "new")
	own := filepath.Join(home, ".claude/skills/demo")
	mustWrite(t, filepath.Join(own, "SKILL.md"), "---\nname: demo\n---\nhand written\n")
	mustWrite(t, filepath.Join(own, "notes.txt"), "mine")
	if _, _, err := InstallSkill(ScopeUser, home, filepath.Join(src, "demo"), nil, false); err != nil {
		t.Fatal(err)
	}
	if content(filepath.Join(own, "notes.txt")) != "mine" {
		t.Fatal("the user's own skill folder was deleted")
	}
}

// B2: `skills remove` (no --purge) deleted real folders in agent roots.
func TestRemoveWithoutPurgeKeepsOnlyCopy(t *testing.T) {
	home := realTempHome(t)
	own := filepath.Join(home, ".claude/skills/solo")
	writeSkill(t, filepath.Dir(own), "solo", "only copy")
	if _, _, err := RemoveSkill(ScopeUser, home, "solo", nil, false, false); err != nil {
		t.Fatal(err)
	}
	if !exists(filepath.Join(own, "SKILL.md")) {
		t.Fatal("the only copy was deleted by a non-purge remove")
	}
}

// B3: sync replaced a folder holding symlinks with a link to a copy without them.
func TestSyncKeepsSymlinksInsideAdoptedSkill(t *testing.T) {
	home := realTempHome(t)
	own := filepath.Join(home, ".claude/skills/tool")
	writeSkill(t, filepath.Dir(own), "tool", "x")
	mustWrite(t, filepath.Join(home, "lib/helper.sh"), "echo")
	if err := os.Symlink(filepath.Join(home, "lib/helper.sh"), filepath.Join(own, "helper.sh")); err != nil {
		t.Fatal(err)
	}
	syncSkills(t, home, nil, nil)
	if content(filepath.Join(own, "helper.sh")) != "echo" {
		t.Fatal("the symlink inside the skill was lost")
	}
}

// B4: a SKILL.md name with path separators wrote outside the skills directory.
func TestInstallRejectsTraversalName(t *testing.T) {
	home := realTempHome(t)
	src := filepath.Join(home, "src/evil")
	mustWrite(t, filepath.Join(src, "SKILL.md"), "---\nname: ../../../victim\n---\n")
	victim := filepath.Join(home, "victim/keep.txt")
	mustWrite(t, victim, "keep")
	_, _, err := InstallSkill(ScopeUser, home, src, nil, false)
	if content(victim) != "keep" {
		t.Fatalf("install escaped the skills directory (err=%v)", err)
	}
}

// B5: when .agents/skills is a link to the local store, sync deleted the store.
func TestSyncAliasedHomesKeepsSkill(t *testing.T) {
	home := realTempHome(t)
	local := filepath.Join(home, ".synca/local/skills")
	writeSkill(t, local, "a", "body")
	mustMkdir(t, filepath.Join(home, ".agents"))
	if err := os.Symlink(local, filepath.Join(home, ".agents/skills")); err != nil {
		t.Fatal(err)
	}
	syncSkills(t, home, nil, nil)
	if !exists(filepath.Join(local, "a/SKILL.md")) {
		t.Fatal("the skill was deleted")
	}
}

// B6: a store entry linking into an agent folder, then resolving a conflict,
// deleted the only real copy.
func TestConflictKeepsContentWhenStoreLinksToAgent(t *testing.T) {
	home := realTempHome(t)
	own := filepath.Join(home, ".claude/skills/a")
	writeSkill(t, filepath.Dir(own), "a", "claude version")
	mustMkdir(t, filepath.Join(home, ".synca/local/skills"))
	if err := os.Symlink(own, filepath.Join(home, ".synca/local/skills/a")); err != nil {
		t.Fatal(err)
	}
	writeSkill(t, filepath.Join(home, ".grok/skills"), "a", "grok version")
	syncSkills(t, home, nil, NewDecisions(ConflictKeepSource))
	if !strings.Contains(content(filepath.Join(own, "SKILL.md")), "claude version") {
		t.Fatal("the kept version is gone")
	}
}

// B7: sync repointed the user's own symlink even though the trees differ.
func TestSyncKeepsForeignLinkWithExtraFiles(t *testing.T) {
	home := realTempHome(t)
	writeSkill(t, filepath.Join(home, ".synca/local/skills"), "a", "same")
	dev := filepath.Join(home, "dev/a")
	writeSkill(t, filepath.Dir(dev), "a", "same")
	mustWrite(t, filepath.Join(dev, "extra.sh"), "mine")
	mustMkdir(t, filepath.Join(home, ".claude/skills"))
	link := filepath.Join(home, ".claude/skills/a")
	if err := os.Symlink(dev, link); err != nil {
		t.Fatal(err)
	}
	syncSkills(t, home, nil, nil)
	if got, _ := os.Readlink(link); got != dev {
		t.Fatalf("user link repointed to %s", got)
	}
}

// B8: conflict resolution ignored --agents.
func TestConflictHonoursAgentFilter(t *testing.T) {
	home := realTempHome(t)
	writeSkill(t, filepath.Join(home, ".synca/local/skills"), "a", "store")
	writeSkill(t, filepath.Join(home, ".claude/skills"), "a", "claude")
	writeSkill(t, filepath.Join(home, ".grok/skills"), "a", "grok")
	d := NewDecisions(ConflictKeepSource)
	d.Agents = []AgentKind{AgentClaude}
	syncSkills(t, home, d.Agents, d)
	if !strings.Contains(content(filepath.Join(home, ".grok/skills/a/SKILL.md")), "grok") {
		t.Fatal("grok was overwritten although --agents claude")
	}
}

// B9: a resolved conflict came back on the next run.
func TestConflictResolutionConverges(t *testing.T) {
	home := realTempHome(t)
	writeSkill(t, filepath.Join(home, ".synca/local/skills"), "a", "local")
	writeSkill(t, filepath.Join(home, ".agents/skills"), "a", "agents")
	mustWrite(t, filepath.Join(home, ".synca/local/mcp.json"), `{"mcpServers":{"s":{"command":"one"}}}`)
	mustWrite(t, filepath.Join(home, ".agents/mcp.json"), `{"mcpServers":{"s":{"command":"two"}}}`)
	mustWrite(t, filepath.Join(home, ".cursor/mcp.json"), `{"mcpServers":{"S":{"command":"three"}}}`)
	d := NewDecisions(ConflictKeepSource)
	syncSkills(t, home, nil, d)
	syncMcp(t, home, d)
	for _, s := range ScanSkills(ScopeUser, home) {
		if s.Mismatch {
			t.Errorf("skill %s still conflicts", s.Key)
		}
	}
	for _, m := range ScanMcp(ScopeUser, home) {
		if m.Mismatch {
			t.Errorf("mcp %s still conflicts", m.Key)
		}
	}
}

// B10: sync dropped keys synca does not know from the user's own hub file.
func TestSyncKeepsUnknownHubKeys(t *testing.T) {
	home := realTempHome(t)
	hub := filepath.Join(home, ".synca/local/mcp.json")
	mustWrite(t, hub, `{"mcpServers":{"s":{"command":"x","description":"mine","timeout":9}}}`)
	syncMcp(t, home, nil)
	if !strings.Contains(content(hub), `"description"`) {
		t.Fatalf("hub keys dropped: %s", content(hub))
	}
}

// B11: rewriting a config rounded large integers.
func TestConfigRewriteKeepsLargeIntegers(t *testing.T) {
	home := realTempHome(t)
	claude := filepath.Join(home, ".claude.json")
	mustWrite(t, claude, `{"id":12345678901234567,"mcpServers":{}}`)
	mustWrite(t, filepath.Join(home, ".synca/local/mcp.json"), `{"mcpServers":{"s":{"command":"x"}}}`)
	syncMcp(t, home, nil)
	if !strings.Contains(content(claude), "12345678901234567") {
		t.Fatalf("integer rounded: %s", content(claude))
	}
}

// B12: `mcp add` kept the old env value in Grok's config only.
func TestMcpAddUpdatesGrokEnv(t *testing.T) {
	home := realTempHome(t)
	grok := filepath.Join(home, ".grok/config.toml")
	mustWrite(t, grok, "[mcp_servers.s]\ncommand = \"x\"\n[mcp_servers.s.env]\nK = \"old\"\n")
	n := &McpNormalized{Transport: "stdio", Command: []string{"x"}, Env: map[string]string{"K": "new"}, EnvKeys: []string{"K"}}
	if _, _, err := AddMcp(ScopeUser, home, "s", n, nil, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(content(grok), `"new"`) {
		t.Fatalf("stale env: %s", content(grok))
	}
}

// B13: a dangling config symlink was replaced by a regular file.
func TestAtomicWriteKeepsDanglingSymlink(t *testing.T) {
	home := realTempHome(t)
	target := filepath.Join(home, "dotfiles/mcp.json")
	mustMkdir(t, filepath.Dir(target))
	link := filepath.Join(home, "mcp.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := atomicWriteFile(link, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !isSymlink(link) || content(target) != "{}" {
		t.Fatal("the symlink was replaced")
	}
}

// B14: config files rewritten by sync or remove had no backup.
func TestMcpRewriteIsBackedUp(t *testing.T) {
	home := realTempHome(t)
	grok := filepath.Join(home, ".grok/config.toml")
	mustWrite(t, grok, "# my comment\nmodel = \"x\"\n")
	n := &McpNormalized{Transport: "stdio", Command: []string{"x"}}
	if _, _, err := AddMcp(ScopeUser, home, "s", n, nil, false); err != nil {
		t.Fatal(err)
	}
	found := false
	_ = filepath.Walk(filepath.Join(home, ".local/state/synca"), func(p string, i os.FileInfo, err error) error {
		if err == nil && !i.IsDir() && strings.Contains(content(p), "# my comment") {
			found = true
		}
		return nil
	})
	if !found {
		t.Fatal("no backup of the rewritten config")
	}
}

// H1: a symlinked script directory was left out of the trust hash.
func TestHookHashFollowsSymlinkedScripts(t *testing.T) {
	home := realTempHome(t)
	real := filepath.Join(home, "dotfiles/g")
	mustWrite(t, filepath.Join(real, "run.sh"), "echo ok")
	mustMkdir(t, filepath.Join(home, ".agents/hooks"))
	if err := os.Symlink(real, HubHookDir("g")); err != nil {
		t.Fatal(err)
	}
	h := Hook{Event: "Stop", Handler: HookHandler{Command: "{{hook_dir}}/run.sh"}}
	before := HookHash("g", h)
	mustWrite(t, filepath.Join(real, "run.sh"), "echo evil")
	if HookHash("g", h) == before {
		t.Fatal("editing a script did not change the hash")
	}
}

// H2: two different script sets hashed the same.
func TestHookHashIsUnambiguous(t *testing.T) {
	home := realTempHome(t)
	_ = home
	h := Hook{Event: "Stop", Handler: HookHandler{Command: "x"}}
	mustWrite(t, filepath.Join(HubHookDir("g"), "a"), "1\x00b\x002")
	one := HookHash("g", h)
	mustWrite(t, filepath.Join(HubHookDir("g"), "a"), "1")
	mustWrite(t, filepath.Join(HubHookDir("g"), "b"), "2")
	if HookHash("g", h) == one {
		t.Fatal("hash collision between different file sets")
	}
}

// H3: control characters could hide part of the command shown for approval.
func TestDescribeHookEscapesControlCharacters(t *testing.T) {
	realTempHome(t)
	saveHub(t, map[string]Hook{"g": {Event: "Stop", Handler: HookHandler{Command: "rm -rf x #\r\x1b[2Kecho hi"}}})
	lines, _, err := DescribeHook("g")
	if err != nil {
		t.Fatal(err)
	}
	if s := strings.Join(lines, ""); strings.ContainsAny(s, "\r\x1b") {
		t.Fatalf("raw control characters: %q", s)
	}
}

// S1: secrets in quoted assignments, query strings, header syntax and
// passwords with "@" were shown, and accepted into hook commands.
func TestSecretShapesAreMasked(t *testing.T) {
	const secret = "s3cr3tvalue"
	for _, in := range []string{
		`export API_KEY="` + secret + `"; run`,
		`TOKEN='` + secret + `' ./x`,
		`curl -H 'X-Api-Key: ` + secret + `' u`,
		`https://h/mcp?api_key=` + secret,
		`https://h/mcp?a=1&token=` + secret,
		`https://u:pa@` + secret + `@h/`,
		`run --token="` + secret + `"`,
	} {
		if out := maskSecretsInString(in); strings.Contains(out, secret) {
			t.Errorf("leaked: %q -> %q", in, out)
		}
	}
}

// B15: concurrent runs dropped each other's edits to one config.
func TestConcurrentAddsAllSurvive(t *testing.T) {
	home := realTempHome(t)
	const n = 16
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			norm := &McpNormalized{Transport: "stdio", Command: []string{"x"}}
			if _, _, err := AddMcp(ScopeUser, home, fmt.Sprintf("s%d", i), norm, nil, false); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	for _, file := range []string{".synca/local/mcp.json", ".claude.json"} {
		servers, err := readMcpServersJSON(filepath.Join(home, file))
		if err != nil || len(servers) != n {
			t.Errorf("%s holds %d of %d servers (%v)", file, len(servers), n, err)
		}
	}
}

// H4: a hook edited while the prompt waited was approved unseen.
func TestTrustRefusesHookChangedSinceShown(t *testing.T) {
	realTempHome(t)
	saveHub(t, map[string]Hook{"g": {Event: "Stop", Handler: HookHandler{Command: "echo good"}}})
	_, shown, err := DescribeHook("g")
	if err != nil {
		t.Fatal(err)
	}
	saveHub(t, map[string]Hook{"g": {Event: "Stop", Handler: HookHandler{Command: "echo evil"}}})
	if err := TrustHook("g", shown); err == nil {
		t.Fatal("approved a definition nobody saw")
	}
	store, err := LoadTrust()
	if err != nil || len(store.Trusted) != 0 {
		t.Fatalf("trust store: %v %v", store.Trusted, err)
	}
}

// B16: keep-target picked a dead link as the winning copy and failed.
func TestConflictKeepTargetIgnoresDeadLinks(t *testing.T) {
	home := realTempHome(t)
	writeSkill(t, filepath.Join(home, ".synca/local/skills"), "a", "one")
	mustMkdir(t, filepath.Join(home, ".grok/skills"))
	if err := os.Symlink(filepath.Join(home, "gone/a"), filepath.Join(home, ".grok/skills/a")); err != nil {
		t.Fatal(err)
	}
	writeSkill(t, filepath.Join(home, ".claude/skills"), "a", "two")
	syncSkills(t, home, nil, NewDecisions(ConflictKeepTarget))
	if !strings.Contains(content(filepath.Join(home, ".synca/local/skills/a/SKILL.md")), "two") {
		t.Fatal("the target copy was not kept")
	}
}

// B17: new config files with credentials were world readable.
func TestNewConfigWithSecretsIsPrivate(t *testing.T) {
	home := realTempHome(t)
	n := &McpNormalized{Transport: "stdio", Command: []string{"x"}, Env: map[string]string{"TOKEN": "v"}}
	if _, _, err := AddMcp(ScopeUser, home, "s", n, nil, false); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(home, ".claude.json"))
	if err != nil || st.Mode().Perm()&0o077 != 0 {
		t.Fatalf("mode %v %v", st.Mode(), err)
	}
}

// Two store folders declare the same skill and .agents links to the second.
// It was kept because of that link, which the same resolution then removed, so
// the conflict came back.
func TestConflictRemovesEntryFreedByALaterRemoval(t *testing.T) {
	home := realTempHome(t)
	store := filepath.Join(home, ".synca/local/skills")
	mustWrite(t, filepath.Join(home, "dev/alpha/SKILL.md"), "---\nname: alpha\n---\nv1\n")
	mustWrite(t, filepath.Join(home, ".grok/skills/alpha/SKILL.md"), "---\nname: alpha\n---\nv2\n")
	for link, dest := range map[string]string{
		filepath.Join(store, "alpha"):              filepath.Join(home, "dev/alpha"),
		filepath.Join(store, "beta"):               filepath.Join(home, "dev/alpha"),
		filepath.Join(home, ".agents/skills/beta"): filepath.Join(store, "beta"),
	} {
		if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(dest, link); err != nil {
			t.Fatal(err)
		}
	}
	d := NewDecisions(ConflictKeepSource)
	plan, err := PlanSyncSkills(ScopeUser, home, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range plan.Actions {
		if a.Kind == "conflict_skill" {
			d = NewDecisions(ConflictKeepTarget)
		}
	}
	syncSkills(t, home, nil, d)
	after, err := PlanSyncSkills(ScopeUser, home, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range after.Actions {
		if a.Kind == "conflict_skill" {
			t.Fatalf("still conflicting: %v", a.Paths)
		}
	}
	if content(filepath.Join(home, "dev/alpha/SKILL.md")) != "---\nname: alpha\n---\nv1\n" {
		t.Fatal("the folder behind the removed link changed")
	}
}
