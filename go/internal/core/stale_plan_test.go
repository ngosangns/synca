package core

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// A plan is computed without the write lock, and the CLI may then wait at a
// conflict prompt. These properties let a person (or another synca) change
// files between plan and apply, and require that what they left is still on
// disk, in place or in a backup.

// someoneEdits makes one change under the skill roots. Every body it writes is
// unique, so it can be told apart afterwards.
func (g layoutGen) someoneEdits(n int) {
	root := rapid.SampledFrom(append(append([]string{}, modelHomes...), modelAgents...)).Draw(g.t, "root")
	name := rapid.SampledFrom(modelSkills).Draw(g.t, "skill")
	dir := filepath.Join(g.home, root, name)
	body := fmt.Sprintf("---\nname: %s\n---\nedit %d\n", name, n)
	switch rapid.SampledFrom([]string{"edit", "addfile", "delete", "replace", "relink"}).Draw(g.t, "what") {
	case "edit":
		if _, err := os.Stat(dir); err == nil {
			g.write(filepath.Join(dir, "SKILL.md"), body)
		}
	case "addfile":
		if _, err := os.Stat(dir); err == nil {
			g.write(filepath.Join(dir, "notes.txt"), body)
		}
	case "delete":
		_ = os.RemoveAll(dir)
	case "replace":
		_ = os.RemoveAll(dir)
		g.write(filepath.Join(dir, "SKILL.md"), body)
	case "relink":
		other := fmt.Sprintf("work%d", n)
		g.write(filepath.Join(g.home, "dev", other, "SKILL.md"), body)
		_ = os.RemoveAll(dir)
		g.link(filepath.Join(g.home, "dev", other), dir)
	}
}

func TestModelStalePlanKeepsSkillContent(t *testing.T) {
	old := os.Getenv("HOME")
	defer os.Setenv("HOME", old)
	rapid.Check(t, func(t *rapid.T) {
		home, g := newModelHome(t)
		defer os.RemoveAll(home)
		g.skills()
		policy := rapid.SampledFrom([]ConflictPolicy{ConflictSkip, ConflictKeepSource, ConflictKeepTarget}).Draw(t, "policy")
		plan, err := PlanSyncSkills(ScopeUser, home, nil, "")
		if err != nil {
			t.Fatal(err)
		}
		for i := range rapid.IntRange(1, 3).Draw(t, "edits") {
			g.someoneEdits(i)
		}
		before, start := contents(home), snapshot(home)
		// A stale action may fail; it must not destroy.
		log, _ := ApplyPlan(plan, home, ScopeUser, NewDecisions(policy))
		after := contents(home)
		for body := range before {
			if !after[body] {
				t.Fatalf("content %q is gone\nstart:\n%s\nlog:\n%s\nend:\n%s", body, start, strings.Join(log, "\n"), snapshot(home))
			}
		}
	})
}

// definitions is every "server=fingerprint" in any config file under home,
// backups included.
func definitions(home string) map[string]bool {
	out := map[string]bool{}
	_ = filepath.WalkDir(home, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		agent := AgentClaude
		switch {
		case strings.HasSuffix(p, ".toml"):
			agent = AgentGrok
		case strings.HasSuffix(p, "opencode.json"):
			agent = AgentOpenCode
		case !strings.HasSuffix(p, ".json") || strings.HasSuffix(p, "mcp-written.json"):
			return nil
		}
		servers, err := ReadMcpServers(agent, p)
		if err != nil {
			return nil
		}
		for name, n := range servers {
			out[NormalizeKey(name)+"="+McpFingerprint(&n)] = true
		}
		return nil
	})
	return out
}

func TestModelStalePlanKeepsMcpDefinitions(t *testing.T) {
	old := os.Getenv("HOME")
	defer os.Setenv("HOME", old)
	rapid.Check(t, func(t *rapid.T) {
		home, g := newModelHome(t)
		defer os.RemoveAll(home)
		g.mcp()
		policy := rapid.SampledFrom([]ConflictPolicy{ConflictSkip, ConflictKeepSource, ConflictKeepTarget}).Draw(t, "policy")
		plan, err := PlanSyncMcp(ScopeUser, home, nil, "")
		if err != nil {
			t.Fatal(err)
		}
		for i := range rapid.IntRange(1, 3).Draw(t, "edits") {
			file := rapid.SampledFrom(modelMcpFiles).Draw(t, "file")
			key := rapid.SampledFrom([]string{"one", "two", "three"}).Draw(t, "key")
			path := filepath.Join(home, file)
			agent := AgentClaude
			switch {
			case strings.HasSuffix(file, ".toml"):
				agent = AgentGrok
			case strings.Contains(file, "opencode"):
				agent = AgentOpenCode
			}
			if rapid.IntRange(0, 3).Draw(t, "delete") == 0 {
				_ = os.Remove(path)
				continue
			}
			n := &McpNormalized{Transport: "stdio", Command: []string{fmt.Sprintf("edit%d", i)}}
			if err := putMcp(path, agent, key, n, false); err != nil {
				t.Fatal(err)
			}
			// The person's own write, not one synca may skip backing up.
			ownWrites.Clear()
		}
		before, start := definitions(home), snapshot(home)
		log, _ := ApplyPlan(plan, home, ScopeUser, NewDecisions(policy))
		after := definitions(home)
		for def := range before {
			if !after[def] {
				t.Fatalf("server %s is gone\nstart:\n%s\nlog:\n%s\nend:\n%s", def, start, strings.Join(log, "\n"), snapshot(home))
			}
		}
	})
}
