package core

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// Model-based tests: random skill and MCP layouts, including the awkward ones
// (links into each other, links inside skills, dead links, different content
// under one name), then the real planner and apply. The invariants are those of
// REQUIREMENTS.md: nothing a person wrote is lost or changed, a second run does
// nothing, and a resolved conflict stays resolved.

var (
	modelHomes  = []string{".synca/local/skills", ".agents/skills"}
	modelAgents = []string{".claude/skills", ".grok/skills", ".cursor/skills"}
	modelSkills = []string{"alpha", "beta"}
	// modelScope is the scope of the layout being run: the user's home, or a
	// project inside it. Both use the same relative skill folders.
	modelScope = ScopeUser
)

type layoutGen struct {
	t    *rapid.T
	home string
}

func (g layoutGen) write(path, body string) {
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	_ = os.WriteFile(path, []byte(body), 0o644)
}

func (g layoutGen) link(target, path string) {
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	_ = os.Symlink(target, path)
}

func (g layoutGen) skillDir(dir, name string) {
	body := rapid.SampledFrom([]string{"v1", "v1", "v2"}).Draw(g.t, "body")
	g.write(filepath.Join(dir, "SKILL.md"), "---\nname: "+name+"\n---\n"+body+"\n")
	switch rapid.SampledFrom([]string{"none", "none", "file", "file2", "abslink", "rellink", "outlink"}).Draw(g.t, "extra") {
	case "file":
		g.write(filepath.Join(dir, "scripts/run.sh"), "one")
	case "file2":
		g.write(filepath.Join(dir, "scripts/run.sh"), "two")
	case "abslink":
		g.link(filepath.Join(g.home, "lib/tool"), filepath.Join(dir, "tool"))
	case "rellink":
		g.link("SKILL.md", filepath.Join(dir, "alias.md"))
	case "outlink":
		g.link("../../../lib/tool", filepath.Join(dir, "out"))
	}
}

func (g layoutGen) skills() {
	g.write(filepath.Join(g.home, "lib/tool"), "shared tool")
	g.write(filepath.Join(g.home, "dev/alpha/SKILL.md"), "---\nname: alpha\n---\nv1\n")
	g.write(filepath.Join(g.home, "dev/alpha/wip.txt"), "work in progress")
	for _, name := range modelSkills {
		for _, root := range append(append([]string{}, modelHomes...), modelAgents...) {
			path := filepath.Join(g.home, root, name)
			switch rapid.SampledFrom([]string{"absent", "absent", "dir", "dir", "tolocal", "toagents", "toclaude", "todev", "dead"}).Draw(g.t, root+"/"+name) {
			case "dir":
				g.skillDir(path, name)
			case "tolocal":
				g.link(filepath.Join(g.home, ".synca/local/skills", name), path)
			case "toagents":
				g.link(filepath.Join(g.home, ".agents/skills", name), path)
			case "toclaude":
				g.link(filepath.Join(g.home, ".claude/skills", name), path)
			case "todev":
				g.link(filepath.Join(g.home, "dev/alpha"), path)
			case "dead":
				g.link(filepath.Join(g.home, "nowhere", name), path)
			}
		}
	}
	// A whole root reached through another name.
	alias := rapid.SampledFrom([]string{"", "", "", ".agents/skills", ".cursor/skills"}).Draw(g.t, "alias")
	if alias != "" {
		p := filepath.Join(g.home, alias)
		if _, err := os.Lstat(p); os.IsNotExist(err) {
			g.link(filepath.Join(g.home, ".synca/local/skills"), p)
		}
	}
}

// removeModelHome deletes a layout and, for a project, the home around it.
func removeModelHome(base string) {
	if modelScope == ScopeProject {
		base = filepath.Dir(base)
	}
	_ = os.RemoveAll(base)
}

func newModelHome(t *rapid.T) (string, layoutGen) {
	dir, err := os.MkdirTemp("", "synca-model-*")
	if err != nil {
		t.Fatal(err)
	}
	home, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	os.Setenv("HOME", home)
	modelScope = rapid.SampledFrom([]Scope{ScopeUser, ScopeProject}).Draw(t, "scope")
	if modelScope == ScopeProject {
		home = filepath.Join(home, "project")
		if err := os.MkdirAll(filepath.Join(home, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return home, layoutGen{t, home}
}

// readable maps every path under the skill roots and dev folders that reads as
// a file (through links) to its content.
func readable(home string) map[string]string {
	out := map[string]string{}
	var walk func(path string, depth int)
	walk = func(path string, depth int) {
		st, err := os.Stat(path)
		if err != nil || depth > 6 {
			return
		}
		if !st.IsDir() {
			b, err := os.ReadFile(path)
			if err == nil {
				out[path] = string(b)
			}
			return
		}
		entries, _ := os.ReadDir(path)
		for _, e := range entries {
			walk(filepath.Join(path, e.Name()), depth+1)
		}
	}
	for _, root := range append(append([]string{"dev", "lib"}, modelHomes...), modelAgents...) {
		walk(filepath.Join(home, root), 0)
	}
	return out
}

// snapshot is every entry under home except synca's state directory.
func snapshot(home string) string {
	var lines []string
	_ = filepath.WalkDir(home, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if p == filepath.Join(home, ".local") {
			return filepath.SkipDir
		}
		rel, _ := filepath.Rel(home, p)
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			target, _ := os.Readlink(p)
			lines = append(lines, rel+" -> "+target)
		case d.IsDir():
			lines = append(lines, rel+"/")
		default:
			b, _ := os.ReadFile(p)
			info, _ := d.Info()
			lines = append(lines, fmt.Sprintf("%s %v %q", rel, info.Mode().Perm(), b))
		}
		return nil
	})
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

// lineDiff lists the snapshot lines only one side has.
func lineDiff(a, b string) string {
	in := map[string]int{}
	for _, l := range strings.Split(a, "\n") {
		in[l]++
	}
	for _, l := range strings.Split(b, "\n") {
		in[l]--
	}
	var out []string
	for l, n := range in {
		switch {
		case n > 0:
			out = append(out, "- "+l)
		case n < 0:
			out = append(out, "+ "+l)
		}
	}
	sort.Strings(out)
	return strings.Join(out, "\n")
}

func modelSync(t *rapid.T, home string, policy ConflictPolicy) []string {
	sp, err := PlanSyncSkills(modelScope, home, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	mp, err := PlanSyncMcp(modelScope, home, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	log, err := ApplyPlan(MergePlans(sp, mp), home, modelScope, NewDecisions(policy))
	if err != nil {
		t.Fatalf("apply: %v\n%s", err, strings.Join(log, "\n"))
	}
	return log
}

func TestModelSkillSyncKeepsContentAndIsIdempotent(t *testing.T) {
	old := os.Getenv("HOME")
	defer os.Setenv("HOME", old)
	rapid.Check(t, func(t *rapid.T) {
		home, g := newModelHome(t)
		defer removeModelHome(home)
		g.skills()
		before, start := readable(home), snapshot(home)
		log := modelSync(t, home, ConflictSkip)
		after := readable(home)
		for path, body := range before {
			if got, ok := after[path]; !ok || got != body {
				// An exact copy in the other home is dropped by design.
				rel := strings.TrimPrefix(path, home+"/")
				if dup, ok2 := strings.CutPrefix(rel, ".agents/"); ok2 && after[filepath.Join(home, ".synca/local", dup)] == body {
					continue
				}
				t.Fatalf("sync changed %s (%q -> %q, present=%t)\nstart:\n%s\nlog:\n%s", path, body, got, ok, start, strings.Join(log, "\n"))
			}
		}
		once := snapshot(home)
		log2 := modelSync(t, home, ConflictSkip)
		if twice := snapshot(home); once != twice {
			t.Fatalf("second sync changed files\ndiff:\n%s\nstart:\n%s\nfirst log:\n%s\nsecond log:\n%s", lineDiff(once, twice), start, strings.Join(log, "\n"), strings.Join(log2, "\n"))
		}
	})
}

// contents is every file body anywhere under HOME, backups included.
func contents(string) map[string]bool {
	home := os.Getenv("HOME")
	out := map[string]bool{}
	_ = filepath.WalkDir(home, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			b, _ := os.ReadFile(p)
			out[string(b)] = true
		}
		return nil
	})
	return out
}

func unresolved(home string) []string {
	var out []string
	for _, s := range ScanSkills(modelScope, home) {
		if s.Mismatch {
			out = append(out, "skill "+s.Key)
		}
	}
	for _, m := range ScanMcp(modelScope, home) {
		if m.Mismatch {
			out = append(out, "mcp "+m.Key)
		}
	}
	return out
}

func TestModelConflictPolicyConvergesAndBacksUp(t *testing.T) {
	old := os.Getenv("HOME")
	defer os.Setenv("HOME", old)
	rapid.Check(t, func(t *rapid.T) {
		home, g := newModelHome(t)
		defer removeModelHome(home)
		g.skills()
		policy := rapid.SampledFrom([]ConflictPolicy{ConflictKeepSource, ConflictKeepTarget}).Draw(t, "policy")
		before, start := contents(home), snapshot(home)
		log := modelSync(t, home, policy)
		after := contents(home)
		for body := range before {
			if !after[body] {
				t.Fatalf("content %q is gone without a backup\nstart:\n%s\nlog:\n%s", body, start, strings.Join(log, "\n"))
			}
		}
		if left := unresolved(home); len(left) > 0 {
			t.Fatalf("still conflicting: %v\nstart:\n%s\nlog:\n%s\nend:\n%s", left, start, strings.Join(log, "\n"), snapshot(home))
		}
	})
}

func TestModelInstallAndRemoveKeepContent(t *testing.T) {
	old := os.Getenv("HOME")
	defer os.Setenv("HOME", old)
	rapid.Check(t, func(t *rapid.T) {
		home, g := newModelHome(t)
		defer removeModelHome(home)
		g.skills()
		src := filepath.Join(home, "incoming/alpha")
		g.write(filepath.Join(src, "SKILL.md"), "---\nname: alpha\n---\nincoming\n")
		before, start := contents(home), snapshot(home)
		var log []string
		if rapid.Bool().Draw(t, "install") {
			_, log, _ = InstallSkill(modelScope, home, src, nil, false)
		} else {
			name := rapid.SampledFrom(modelSkills).Draw(t, "name")
			_, log, _ = RemoveSkill(modelScope, home, name, nil, false, false)
		}
		after := contents(home)
		for body := range before {
			if !after[body] {
				t.Fatalf("content %q is gone\nstart:\n%s\nlog:\n%s", body, start, strings.Join(log, "\n"))
			}
		}
		for _, k := range []string{"dev/alpha/wip.txt", "lib/tool"} {
			if _, err := os.ReadFile(filepath.Join(home, k)); err != nil {
				t.Fatalf("%s was touched: %v", k, err)
			}
		}
	})
}

// ---------- MCP ----------

func modelMcpFiles(base string) []agentPath {
	var out []agentPath
	for _, p := range McpConfigPaths(modelScope, base) {
		switch p.Agent {
		case AgentAgents, AgentClaude, AgentCursor, AgentOpenCode, AgentGrok:
			out = append(out, p)
		}
	}
	return out
}

func (g layoutGen) mcp() {
	for _, file := range modelMcpFiles(g.home) {
		path, agent := file.Path, file.Agent
		var servers []*McpNormalized
		var names []string
		for _, key := range []string{"one", "two"} {
			if !rapid.Bool().Draw(g.t, path+" "+key) {
				continue
			}
			n := &McpNormalized{Transport: rapid.SampledFrom([]string{"stdio", "stdio", "http", "sse"}).Draw(g.t, "transport")}
			switch n.Transport {
			case "stdio":
				n.Command = []string{rapid.SampledFrom([]string{"run", "run2"}).Draw(g.t, "cmd")}
				if rapid.Bool().Draw(g.t, "args") {
					n.Args = []string{"--x", "a b"}
				}
			default:
				u := "https://example.test/mcp"
				if n.Transport == "sse" {
					u = "https://example.test/sse"
				}
				n.URL = &u
			}
			if rapid.Bool().Draw(g.t, "env") {
				n.Env = map[string]string{rapid.SampledFrom([]string{"K", "L"}).Draw(g.t, "envkey"): "v"}
			}
			if n.URL != nil && rapid.Bool().Draw(g.t, "header") {
				n.Headers = map[string]string{"Authorization": "Bearer t"}
			}
			servers = append(servers, n)
			names = append(names, rapid.SampledFrom([]string{key, strings.ToUpper(key)}).Draw(g.t, "name"))
		}
		for i, n := range servers {
			if err := putMcp(path, agent, names[i], n, false); err != nil {
				g.t.Fatal(err)
			}
		}
	}
	// The layout is the person's, not something this run of synca wrote.
	ownWrites.Clear()
}

func TestModelMcpSync(t *testing.T) {
	old := os.Getenv("HOME")
	defer os.Setenv("HOME", old)
	rapid.Check(t, func(t *rapid.T) {
		home, g := newModelHome(t)
		defer removeModelHome(home)
		g.mcp()
		policy := rapid.SampledFrom([]ConflictPolicy{ConflictSkip, ConflictKeepSource, ConflictKeepTarget}).Draw(t, "policy")
		start := snapshot(home)
		before := ScanMcp(modelScope, home)
		log := modelSync(t, home, policy)
		if policy == ConflictSkip {
			// Every server a file had is still there and means the same.
			now := map[string]string{}
			for _, m := range ScanMcp(modelScope, home) {
				for _, p := range m.Presence {
					now[p.Path+" "+m.Key] = p.Fingerprint
				}
			}
			for _, m := range before {
				for _, p := range m.Presence {
					// The copy in the other home is removed once the owning home has it.
					if p.Path == InstalledMcpPath(modelScope, home) && !m.Mismatch {
						continue
					}
					if now[p.Path+" "+m.Key] != p.Fingerprint {
						t.Fatalf("%s in %s changed\nstart:\n%s\nlog:\n%s", m.Key, p.Path, start, strings.Join(log, "\n"))
					}
				}
			}
		} else if left := unresolved(home); len(left) > 0 {
			t.Fatalf("still conflicting: %v\nstart:\n%s\nlog:\n%s\nend:\n%s", left, start, strings.Join(log, "\n"), snapshot(home))
		}
		once := snapshot(home)
		log2 := modelSync(t, home, policy)
		if twice := snapshot(home); once != twice {
			t.Fatalf("second sync changed files\ndiff:\n%s\nstart:\n%s\nsecond log:\n%s", lineDiff(once, twice), start, strings.Join(log2, "\n"))
		}
	})
}
