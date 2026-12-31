package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// reflectHome points HOME at a throwaway directory and builds a fake bot
// folder to reflect into.
func reflectHome(t *testing.T) (home, target string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	target = filepath.Join(home, "bots", "tester")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	return home, target
}

func reflectSkill(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, name), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, name, "SKILL.md"), "---\nname: "+name+"\n---\n"+body)
}

func reflectAddUser(t *testing.T, target string, policy ConflictPolicy) *Reflection {
	t.Helper()
	plan, rec, err := PlanReflectAdd(ScopeUser, HomeDir(), target, ReflectKinds(), policy)
	if err != nil {
		t.Fatalf("plan add: %v", err)
	}
	log, err := ApplyReflectPlan(plan, rec)
	if err != nil {
		t.Fatalf("apply: %v\n%v", err, log)
	}
	if err := SaveReflection(*rec); err != nil {
		t.Fatal(err)
	}
	return rec
}

// reflectPointsAt resolves where a target link lands, following relative
// targets and the macOS /var symlink.
func reflectPointsAt(t *testing.T, link string) string {
	t.Helper()
	dest, ok := linkDestination(link)
	if !ok {
		t.Fatalf("%s is not a link", link)
	}
	return physicalPath(dest)
}

func TestReflectAddApplyAndRemove(t *testing.T) {
	home, target := reflectHome(t)
	reflectSkill(t, filepath.Join(home, ".agents", "skills"), "alpha", "installed copy")
	reflectSkill(t, filepath.Join(home, ".synca", "local", "skills"), "Beta Skill", "local copy")
	writeFile(t, sourceInstructions(ScopeUser, home), "Share the changelog before every release.")
	writeFile(t, filepath.Join(home, ".agents", "mcp.json"), `{"mcpServers":{"ctx":{"command":"npx","args":["-y","ctx"]}}}`)
	saveHub(t, map[string]Hook{"greet": {Event: "SessionStart", Handler: HookHandler{Command: "echo hi"}}})
	trustAll(t)

	rec := reflectAddUser(t, target, ConflictSkip)

	link := filepath.Join(target, "skills", "alpha")
	if got := reflectPointsAt(t, link); got != physicalPath(filepath.Join(home, ".agents", "skills", "alpha")) {
		t.Fatalf("alpha points at %s", got)
	}
	if got := reflectPointsAt(t, filepath.Join(target, "skills", "beta-skill")); got != physicalPath(filepath.Join(home, ".synca", "local", "skills", "Beta Skill")) {
		t.Fatalf("beta points at %s", got)
	}
	mcp := readFile(t, filepath.Join(target, ".mcp.json"))
	if !strings.Contains(mcp, `"ctx"`) || !strings.Contains(mcp, "npx") {
		t.Fatalf(".mcp.json lacks the server: %s", mcp)
	}
	agents := readFile(t, filepath.Join(target, "AGENTS.md"))
	if !strings.Contains(agents, reflectBlockBegin) ||
		!strings.Contains(agents, "Share the changelog before every release.") {
		t.Fatalf("AGENTS.md lacks the managed block: %q", agents)
	}
	settings := readFile(t, filepath.Join(target, ".claude", "settings.json"))
	if !strings.Contains(settings, "echo hi") {
		t.Fatalf("settings.json lacks the hook: %s", settings)
	}
	// The target had no AGENTS.md, .mcp.json or settings.json of its own, so
	// reflect created all three and records them for the removal.
	for _, p := range []string{"AGENTS.md", ".mcp.json", filepath.Join(".claude", "settings.json")} {
		if !rec.hasCreatedFile(filepath.Join(target, p)) {
			t.Errorf("%s was created but not recorded: %v", p, rec.CreatedFiles)
		}
	}
	if FindReflection(target) == nil {
		t.Fatal("the reflection was not stored")
	}

	// A second add of the same target plans no skill work: everything is in place.
	plan2, rec2, err := PlanReflectAdd(ScopeUser, HomeDir(), target, ReflectKinds(), ConflictSkip)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range plan2.Actions {
		if a.Kind == "reflect_link_skill" || a.Kind == "reflect_write_mcp" || a.Kind == "reflect_write_instructions" {
			t.Errorf("re-add plans %s for %s", a.Kind, a.Path)
		}
	}
	log, err := ApplyReflectPlan(plan2, rec2)
	if err != nil {
		t.Fatalf("re-add apply: %v\n%v", err, log)
	}

	// Remove undoes everything reflect wrote and keeps the rest.
	reflectSkill(t, filepath.Join(target, "skills"), "bot-own", "the bot's own skill")
	rplan, err := PlanReflectRemove(*rec)
	if err != nil {
		t.Fatal(err)
	}
	rlog, err := ApplyReflectRemove(rplan, rec)
	if err != nil {
		t.Fatalf("remove apply: %v\n%v", err, rlog)
	}
	if err := ForgetReflection(target); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{link, filepath.Join(target, "skills", "beta-skill")} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Errorf("%s survived the removal", p)
		}
	}
	if st, err := os.Stat(filepath.Join(target, "skills", "bot-own")); err != nil || !st.IsDir() {
		t.Error("the bot's own skill did not survive the removal")
	}
	// Files reflect created whole go away with the reflection; a file the
	// target had of its own keeps its other content.
	for _, p := range []string{".mcp.json", "AGENTS.md"} {
		if _, err := os.Stat(filepath.Join(target, p)); !os.IsNotExist(err) {
			t.Errorf("%s survived the removal: %v", p, err)
		}
	}
	if data, err := os.ReadFile(filepath.Join(target, ".claude", "settings.json")); err == nil &&
		strings.Contains(string(data), "echo hi") {
		t.Errorf("settings.json still holds the hook: %s", data)
	}
	if FindReflection(target) != nil {
		t.Error("the manifest still holds the reflection")
	}
}

func TestReflectDryRunWritesNothing(t *testing.T) {
	_, target := reflectHome(t)
	plan, rec, err := PlanReflectAdd(ScopeUser, HomeDir(), target, ReflectKinds(), ConflictSkip)
	if err != nil {
		t.Fatal(err)
	}
	if plan.DryRun {
		t.Fatal("a raw plan must be applyable; only the CLI sets dry-run")
	}
	dry := *plan
	dry.DryRun = true
	if _, err := ApplyReflectPlan(&dry, rec); err == nil {
		t.Fatal("applying a dry-run plan must be refused")
	}
	rp, err := PlanReflectRemove(*rec)
	if err != nil {
		t.Fatal(err)
	}
	rp.DryRun = true
	if _, err := ApplyReflectRemove(rp, rec); err == nil {
		t.Fatal("applying a dry-run removal must be refused")
	}
	entries, _ := os.ReadDir(target)
	if len(entries) != 0 {
		t.Fatalf("a dry run wrote %d entries", len(entries))
	}
}

func TestReflectSyncPropagates(t *testing.T) {
	home, target := reflectHome(t)
	skills := filepath.Join(home, ".agents", "skills")
	reflectSkill(t, skills, "alpha", "v1")
	hubPath := filepath.Join(home, ".agents", "mcp.json")
	writeFile(t, hubPath, `{"mcpServers":{"ctx":{"command":"npx","args":["-y","ctx"]}}}`)
	rec := reflectAddUser(t, target, ConflictSkip)

	reflectSkill(t, skills, "gamma", "new")
	writeFile(t, hubPath, `{"mcpServers":{"ctx":{"command":"npx","args":["-y","ctx","v2"]},"zzz":{"url":"https://x.example/sse"}}}`)
	plan, err := PlanReflectSync(*rec, ConflictSkip)
	if err != nil {
		t.Fatal(err)
	}
	log, err := ApplyReflectPlan(plan, rec)
	if err != nil {
		t.Fatalf("sync apply: %v\n%v", err, log)
	}
	body := readFile(t, filepath.Join(target, "skills", "alpha", "SKILL.md"))
	if !strings.Contains(body, "v1") {
		t.Error("the link does not follow the source copy")
	}
	if got := reflectPointsAt(t, filepath.Join(target, "skills", "gamma")); !withinSourceHomes(got, skills) {
		t.Errorf("gamma points at %s", got)
	}
	mcp := readFile(t, filepath.Join(target, ".mcp.json"))
	if !strings.Contains(mcp, "v2") || !strings.Contains(mcp, "zzz") {
		t.Fatalf("sync did not update the servers: %s", mcp)
	}

	// Removing a server from the source removes it from the target again.
	writeFile(t, hubPath, `{"mcpServers":{"ctx":{"command":"npx","args":["-y","ctx","v3"]}}}`)
	plan, err = PlanReflectSync(*rec, ConflictSkip)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = ApplyReflectPlan(plan, rec); err != nil {
		t.Fatal(err)
	}
	mcp = readFile(t, filepath.Join(target, ".mcp.json"))
	if strings.Contains(mcp, "zzz") {
		t.Fatalf("a server the source dropped stayed in the target: %s", mcp)
	}
	if !strings.Contains(mcp, "v3") {
		t.Fatalf("the kept server was not updated: %s", mcp)
	}
}

func TestReflectConflictsAreKept(t *testing.T) {
	home, target := reflectHome(t)
	skills := filepath.Join(home, ".agents", "skills")
	reflectSkill(t, skills, "alpha", "source copy")
	// The target already has its own alpha with other content, its own server
	// under the same name, and its own instructions file.
	reflectSkill(t, filepath.Join(target, "skills"), "alpha", "the bot's own copy")
	writeFile(t, filepath.Join(target, ".mcp.json"), `{"mcpServers":{"ctx":{"command":"bun","args":["x"]}}}`)
	writeFile(t, filepath.Join(target, "AGENTS.md"), "Bot rules: never touch bot.json.\n")
	writeFile(t, filepath.Join(home, ".agents", "mcp.json"), `{"mcpServers":{"ctx":{"command":"npx","args":["-y","ctx"]}}}`)
	writeFile(t, sourceInstructions(ScopeUser, home), "user rules")

	plan, rec, err := PlanReflectAdd(ScopeUser, HomeDir(), target, ReflectKinds(), ConflictSkip)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, a := range plan.Actions {
		if strings.HasPrefix(a.Kind, "reflect_conflict_") {
			found[a.Kind] = true
		}
	}
	if !found["reflect_conflict_skill"] || !found["reflect_conflict_mcp"] {
		t.Fatalf("conflicts not planned: %+v", plan.Actions)
	}
	log, err := ApplyReflectPlan(plan, rec)
	if err != nil {
		t.Fatalf("apply: %v\n%v", err, log)
	}
	if body := readFile(t, filepath.Join(target, "skills", "alpha", "SKILL.md")); !strings.Contains(body, "the bot's own copy") {
		t.Error("the target's own skill was overwritten")
	}
	if mcp := readFile(t, filepath.Join(target, ".mcp.json")); strings.Contains(mcp, "npx") {
		t.Errorf("the target's own server was overwritten: %s", mcp)
	}
	if agents := readFile(t, filepath.Join(target, "AGENTS.md")); !strings.HasPrefix(agents, "Bot rules:") {
		t.Errorf("the target's own instructions were not kept: %q", agents)
	} else if !strings.Contains(agents, reflectBlockBegin) {
		t.Errorf("the block was not added around the bot's text: %q", agents)
	}

	// keep-source overwrites, but only after --yes, and a backup exists.
	plan, rec, err = PlanReflectAdd(ScopeUser, HomeDir(), target, []string{ReflectSkills, ReflectMcp}, ConflictKeepSource)
	if err != nil {
		t.Fatal(err)
	}
	log, err = ApplyReflectPlan(plan, rec)
	if err != nil {
		t.Fatalf("keep-source apply: %v\n%v", err, log)
	}
	if body := readFile(t, filepath.Join(target, "skills", "alpha", "SKILL.md")); !strings.Contains(body, "source copy") {
		t.Error("keep-source did not replace the target's skill")
	}
	if mcp := readFile(t, filepath.Join(target, ".mcp.json")); !strings.Contains(mcp, "npx") {
		t.Errorf("keep-source did not replace the server: %s", mcp)
	}
	backedUp := false
	_ = filepath.Walk(filepath.Join(SyncaStateDir(), "backups"), func(p string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() && strings.Contains(p, "SKILL.md") {
			backedUp = true
		}
		return nil
	})
	if !backedUp {
		t.Error("no backup of the overwritten skill was kept")
	}
}

func TestValidateReflectTarget(t *testing.T) {
	home, target := reflectHome(t)
	if err := ValidateReflectTarget("", ScopeUser, home); err == nil {
		t.Error("empty target accepted")
	}
	if err := ValidateReflectTarget("bots/x", ScopeUser, home); err == nil {
		t.Error("relative target accepted")
	}
	if err := ValidateReflectTarget(filepath.Join(home, "missing"), ScopeUser, home); err == nil {
		t.Error("missing target accepted")
	}
	if err := ValidateReflectTarget(home, ScopeUser, home); err == nil {
		t.Error("the home directory was accepted as a target")
	}
	if err := ValidateReflectTarget(filepath.Join(home, ".agents"), ScopeUser, home); err == nil {
		t.Error("a synca home was accepted as a target")
	}
	if err := ValidateReflectTarget(filepath.Join(home, ".agents", "elsewhere"), ScopeUser, home); err == nil {
		t.Error("a folder inside a synca home was accepted")
	}
	if err := ValidateReflectTarget(target, ScopeProject, home); err == nil {
		t.Error("project scope without a git root accepted")
	}
	if err := ValidateReflectTarget(target, ScopeUser, home); err != nil {
		t.Errorf("a plain folder was refused: %v", err)
	}
}

func TestParseReflectKinds(t *testing.T) {
	all, err := ParseReflectKinds("")
	if err != nil || len(all) != 4 {
		t.Fatalf("empty kinds: %v %v", all, err)
	}
	got, err := ParseReflectKinds(" skills, mcp ")
	if err != nil || len(got) != 2 || got[0] != "skills" || got[1] != "mcp" {
		t.Fatalf("csv kinds: %v %v", got, err)
	}
	if _, err := ParseReflectKinds("nope"); err == nil {
		t.Fatal("an unknown kind was accepted")
	}
}

func TestReflectionsManifest(t *testing.T) {
	reflectHome(t)
	if recs, err := LoadReflections(); err != nil || recs != nil {
		t.Fatalf("a missing manifest must read as none: %v %v", recs, err)
	}
	rec := Reflection{Target: "/tmp/one", Scope: ScopeUser.String(), SourceRoot: HomeDir(), Kinds: []string{ReflectSkills}, CreatedAt: "now"}
	if err := SaveReflection(rec); err != nil {
		t.Fatal(err)
	}
	rec2 := Reflection{Target: "/tmp/two", Scope: ScopeProject.String(), SourceRoot: "/repo", Kinds: ReflectKinds(), CreatedAt: "now"}
	if err := SaveReflection(rec2); err != nil {
		t.Fatal(err)
	}
	if err := SaveReflection(Reflection{Target: "/tmp/one", Scope: ScopeUser.String(), SourceRoot: HomeDir(), Kinds: []string{ReflectMcp}, CreatedAt: "later"}); err != nil {
		t.Fatal(err)
	}
	recs, err := LoadReflections()
	if err != nil || len(recs) != 2 {
		t.Fatalf("manifest holds %v: %v", recs, err)
	}
	if got := FindReflection("/tmp/one"); got == nil || !got.HasKind(ReflectMcp) || got.HasKind(ReflectSkills) {
		t.Fatalf("upsert failed: %+v", got)
	}
	if err := ForgetReflection("/tmp/two"); err != nil {
		t.Fatal(err)
	}
	if recs, _ = LoadReflections(); len(recs) != 1 {
		t.Fatalf("forget left %v", recs)
	}
	if err := ForgetReflection("/tmp/one"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ReflectionsPath()); !os.IsNotExist(err) {
		t.Fatal("an empty manifest must remove the file")
	}
}

func TestReflectProjectScope(t *testing.T) {
	home, _ := reflectHome(t)
	root := filepath.Join(home, "repo")
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(home, "bots", "proj-bot")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	reflectSkill(t, filepath.Join(root, ".agents", "skills"), "repo-skill", "repo copy")
	writeFile(t, filepath.Join(root, "AGENTS.md"), "Repo instructions live at the root.")

	plan, rec, err := PlanReflectAdd(ScopeProject, root, target, []string{ReflectSkills, ReflectInstructions}, ConflictSkip)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if rec.SourceRoot != physicalPath(root) {
		t.Fatalf("source root %s", rec.SourceRoot)
	}
	log, err := ApplyReflectPlan(plan, rec)
	if err != nil {
		t.Fatalf("apply: %v\n%v", err, log)
	}
	if got := reflectPointsAt(t, filepath.Join(target, "skills", "repo-skill")); got != physicalPath(filepath.Join(root, ".agents", "skills", "repo-skill")) {
		t.Fatalf("repo-skill points at %s", got)
	}
	if agents := readFile(t, filepath.Join(target, "AGENTS.md")); !strings.Contains(agents, "Repo instructions") {
		t.Errorf("the repo AGENTS.md was not reflected: %q", agents)
	}
	// A target inside the repo is refused.
	if err := ValidateReflectTarget(filepath.Join(root, "sub"), ScopeProject, root); err == nil {
		t.Error("a target inside the source repo was accepted")
	}
}

func TestReflectInstructionsGuardForeignBlock(t *testing.T) {
	home, target := reflectHome(t)
	writeFile(t, sourceInstructions(ScopeUser, home), "user rules")
	// An unterminated block is foreign text; reflect must not edit the file.
	writeFile(t, filepath.Join(target, "AGENTS.md"), "bot text\n<!-- BEGIN synca reflect (managed; do not edit) -->\nno end marker\n")
	plan, rec, err := PlanReflectAdd(ScopeUser, HomeDir(), target, []string{ReflectInstructions}, ConflictSkip)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range plan.Actions {
		if a.Kind == "reflect_write_instructions" {
			t.Fatalf("planned a write over a foreign block: %+v", a)
		}
	}
	log, err := ApplyReflectPlan(plan, rec)
	if err != nil {
		t.Fatalf("apply: %v\n%v", err, log)
	}
	if got := readFile(t, filepath.Join(target, "AGENTS.md")); got != "bot text\n<!-- BEGIN synca reflect (managed; do not edit) -->\nno end marker\n" {
		t.Errorf("the foreign block was changed: %q", got)
	}
}

func TestReflectSourceGone(t *testing.T) {
	home, _ := reflectHome(t)
	root := filepath.Join(home, "repo")
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(home, "bots", "gone-bot")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	reflectSkill(t, filepath.Join(root, ".agents", "skills"), "alpha", "x")
	plan, rec, err := PlanReflectAdd(ScopeProject, root, target, []string{ReflectSkills}, ConflictSkip)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyReflectPlan(plan, rec); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	_, err = PlanReflectSync(*rec, ConflictSkip)
	if err == nil || !strings.Contains(err.Error(), "reflect remove") {
		t.Fatalf("a sync whose source root is gone must hint at remove, got %v", err)
	}
}

func TestJoinAroundBlockStitching(t *testing.T) {
	cases := []struct{ before, after, middle, want string }{
		{"", "", "", ""},
		{"head\n", "", "", "head\n"},
		{"", "tail\n", "", "tail\n"},
		{"head\n", "tail\n", "", "head\n\ntail\n"},
		{"", "", "mid", "mid\n"},
		{"head\n", "", "mid", "head\n\nmid\n"},
		{"", "tail\n", "mid", "mid\n\ntail\n"},
		{"head\n", "tail\n", "mid", "head\n\nmid\n\ntail\n"},
	}
	for _, c := range cases {
		if got := joinAroundBlock(c.before, c.after, c.middle); got != c.want {
			t.Errorf("joinAroundBlock(%q,%q,%q)=%q want %q", c.before, c.after, c.middle, got, c.want)
		}
	}
}
