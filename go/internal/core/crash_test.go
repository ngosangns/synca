package core

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type crashed struct{}

// crashAt runs fn and stops it just before its nth file system change, the way
// a killed process would stop. It reports whether fn got that far.
func crashAt(n int, fn func()) (hit bool) {
	old, seen := step, 0
	step = func() {
		if seen++; seen == n {
			panic(crashed{})
		}
	}
	defer func() {
		step = old
		ownWrites.Clear() // the next run is another process
		if r := recover(); r != nil {
			if _, ok := r.(crashed); !ok {
				panic(r)
			}
			hit = true
		}
	}()
	fn()
	return false
}

// filesWith lists the files under home, outside synca's state, holding needle.
func filesWith(home, needle string) []string {
	var out []string
	_ = filepath.WalkDir(home, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && (p == filepath.Join(home, ".local") || p == filepath.Join(home, ".agents")) {
			return filepath.SkipDir
		}
		// A killed write leaves its temporary file; no agent reads it.
		if d.Type().IsRegular() && !strings.HasPrefix(d.Name(), ".synca-") {
			if b, _ := os.ReadFile(p); strings.Contains(string(b), needle) {
				out = append(out, p)
			}
		}
		return nil
	})
	return out
}

func crashHooksHome(t *testing.T) string {
	home := hooksHome(t)
	for _, d := range []string{".claude", ".grok", ".config/devin", ".config/opencode"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(home, ".claude/settings.json"), claudeSettings)
	return home
}

func stopHook(command string) Hook {
	return Hook{Event: "Stop", Handler: HookHandler{Command: command}}
}

// A sync killed at any point, then run again, must still own what it wrote:
// removing or replacing a hook in the hub takes the old command out of every
// agent. See formal/specs/HookApply.tla.
func TestCrashedHookSyncStillOwnsWhatItWrote(t *testing.T) {
	for _, change := range []string{"remove", "replace"} {
		for _, when := range []string{"first write", "update"} {
			t.Run(change+" after a crashed "+when, func(t *testing.T) {
				for n := 1; ; n++ {
					home := crashHooksHome(t)
					command := "echo one-marker"
					saveHub(t, map[string]Hook{"h": stopHook(command)})
					trustAll(t)
					if when == "update" {
						syncHooks(t, nil, ConflictSkip)
						command = "echo two-marker"
						saveHub(t, map[string]Hook{"h": stopHook(command)})
						trustAll(t)
					}
					plan, err := PlanSyncHooks(nil, ConflictSkip)
					if err != nil {
						t.Fatal(err)
					}
					hit := crashAt(n, func() { _, _ = ApplyHooksPlan(plan) })
					syncHooks(t, nil, ConflictSkip)
					if change == "remove" {
						saveHub(t, map[string]Hook{})
					} else {
						saveHub(t, map[string]Hook{"h": stopHook("echo three-marker")})
						trustAll(t)
					}
					syncHooks(t, nil, ConflictSkip)
					for _, old := range []string{"one-marker", "two-marker"} {
						if left := filesWith(home, old); len(left) > 0 {
							t.Fatalf("crash before change %d: %q still runs from %v", n, old, left)
						}
					}
					if !hit {
						if n < 3 {
							t.Fatalf("only %d crash points were reached", n-1)
						}
						return
					}
				}
			})
		}
	}
}
