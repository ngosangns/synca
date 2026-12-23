package core

import (
	"os"
	"path/filepath"
	"testing"
)

// An approval stores the hash, so a change to HookHash silently withdraws every
// approval on upgrade. The value below was written by a v0.6.3 build.
func TestHookHashKeepsV063Approvals(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".agents", "hooks", "g")
	if err := os.MkdirAll(filepath.Join(dir, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"run.sh": "#!/bin/sh\necho hi\n", "lib/a": "x=1\n"} {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	hub := `{"version":1,"hooks":{"g":{"description":"golden <&>","event":"PreToolUse","tools":["shell"],
		"handler":{"command":"sh {{hook_dir}}/run.sh","timeoutSec":5}}}}`
	if err := os.WriteFile(filepath.Join(home, ".agents", "hooks.json"), []byte(hub), 0o644); err != nil {
		t.Fatal(err)
	}
	file, err := LoadHooksFile()
	if err != nil {
		t.Fatal(err)
	}
	const v063 = "4a76d724b232ff44b4777e5747b2d49560a7fd33bf513ad8179fb2bac1fc88db"
	if got := HookHash("g", file.Hooks["g"]); got != v063 {
		t.Fatalf("hash %s, v0.6.3 wrote %s", got, v063)
	}
}
