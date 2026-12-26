package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// The expected hashes come from the two algorithms of skills@1.12.2 (the lock
// format's owner), transcribed in JavaScript and run over these same files.
var compatSkill = map[string]string{
	"SKILL.md": "---\nname: demo\n---\nbody\r\nmore\r\n", "references/api.md": "a\n", "scripts/run.sh": "echo hi\r\n",
	"Assets/x.bin": "\x00\r\n", "a-b.txt": "1", "a_b.txt": "2", "a.txt": "3", "ab.txt": "4", "B.txt": "5",
	"node_modules/y.js": "n", "dist/z.js": "z", "metadata.json": "{}", "sub/metadata.json": "{}", "a/b": "6",
}

const (
	compatV1Hash = "a454745afcaf51bfb1b6663d3dda2bf1fbb8922461677b4d69b954ef42f0a263"
	compatV2Hash = "52de32b0765d25fefed182a572e83971877b57a734b4101d3eee8533bda04d68"
)

func writeCompatSkill(t *testing.T, dir string) {
	t.Helper()
	for name, body := range compatSkill {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func projectHashAfterRecord(t *testing.T, lockBody string) (string, map[string]any) {
	t.Helper()
	src := filepath.Join(t.TempDir(), "demo")
	writeCompatSkill(t, src)
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(root, "skills-lock.json")
	if lockBody != "" {
		if err := os.WriteFile(lock, []byte(lockBody), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	plan, err := PlanInstallSkill(ScopeProject, root, src, []AgentKind{}, &LockEntry{Source: "o/r", SourceType: "github", SkillPath: "demo/SKILL.md"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyManagePlan(plan, nil); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Skills map[string]map[string]any `json:"skills"`
	}
	data, err := os.ReadFile(lock)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	hash, _ := doc.Skills["demo"]["computedHash"].(string)
	return hash, doc.Skills["demo"]
}

func TestProjectLockHashMatchesTheSkillsCLI(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if got, _ := projectHashAfterRecord(t, ""); got != compatV1Hash {
		t.Errorf("new lock (version 1): computedHash = %s, the skills CLI computes %s", got, compatV1Hash)
	}
	got, entry := projectHashAfterRecord(t, `{"version":2,"skills":{"demo":{"source":"o/r","sourceType":"github","commit":"0123456789012345678901234567890123456789","computedHash":"old"}}}`)
	if got != compatV2Hash {
		t.Errorf("version 2 lock: computedHash = %s, the skills CLI computes %s", got, compatV2Hash)
	}
	// The skills CLI restores a pinned commit: the old one no longer describes
	// what is installed.
	if _, ok := entry["commit"]; ok {
		t.Errorf("stale commit pin kept: %v", entry["commit"])
	}
}
