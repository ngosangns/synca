package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ngosangns/synca/go/internal/core"
)

func reflectCLIHome(t *testing.T) (home, target string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	target = filepath.Join(home, "bots", "tester")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	return home, target
}

func reflectCLIAdd(t *testing.T, target string) reflectAppliedDocument {
	t.Helper()
	out, err := runCLI(t, "reflect", "add", target, "--json")
	if err := ExitCode(err); err != 0 {
		t.Fatalf("reflect add: %v\n%s", err, out)
	}
	var doc reflectAppliedDocument
	if err := unmarshalDoc(t, out, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func unmarshalDoc(t *testing.T, out string, v any) error {
	t.Helper()
	if err := json.Unmarshal([]byte(out), v); err != nil {
		t.Fatalf("decode %q: %v", out, err)
	}
	return nil
}

func TestReflectUsageAndHelp(t *testing.T) {
	if _, err := runCLI(t, "reflect"); ExitCode(err) != ExitUsage {
		t.Fatalf("bare reflect: %v", err)
	}
	out, err := runCLI(t, "reflect", "--help")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "reflect add") || !strings.Contains(out, "USAGE:") {
		t.Fatalf("help: %s", out)
	}
	if _, err := runCLI(t, "reflect", "nope", "--json"); ExitCode(err) != ExitUsage {
		t.Fatalf("unknown subcommand: %v", err)
	}
}

func TestReflectFlagValidation(t *testing.T) {
	home, target := reflectCLIHome(t)
	if _, err := runCLI(t, "reflect", "add", target, "--bogus", "--json"); ExitCode(err) != ExitUsage {
		t.Fatalf("unknown flag: %v", err)
	}
	if _, err := runCLI(t, "reflect", "add", target, "--kinds", "nope", "--json"); ExitCode(err) != ExitUsage {
		t.Fatalf("bad kinds: %v", err)
	}
	if _, err := runCLI(t, "reflect", "add", target, "--on-conflict", "nope", "--json"); ExitCode(err) != ExitUsage {
		t.Fatalf("bad policy: %v", err)
	}
	if _, err := runCLI(t, "reflect", "add", "--json"); ExitCode(err) != ExitUsage {
		t.Fatalf("missing target: %v", err)
	}
	if _, err := runCLI(t, "reflect", "add", target, "--scope", "project", "--cwd", t.TempDir(), "--json"); ExitCode(err) != ExitUnavailable {
		t.Fatalf("project scope without a repo: %v", err)
	}
	if _, err := runCLI(t, "reflect", "sync", filepath.Join(home, "nobody"), "--json"); ExitCode(err) != ExitUnavailable {
		t.Fatalf("sync of an unknown target: %v", err)
	}
	if _, err := runCLI(t, "reflect", "remove", target, "--json"); ExitCode(err) != ExitUnavailable {
		t.Fatalf("remove of an unreflected target: %v", err)
	}
	if _, err := runCLI(t, "reflect", "list", "--scope", "user", "--json"); ExitCode(err) != ExitUsage {
		t.Fatalf("list takes no scope flag: %v", err)
	}
}

func TestReflectAddSyncRemoveJSON(t *testing.T) {
	home, target := reflectCLIHome(t)
	skills := filepath.Join(home, ".agents", "skills")
	if err := os.MkdirAll(filepath.Join(skills, "alpha"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skills, "alpha", "SKILL.md"), []byte("---\nname: alpha\n---\nv1"), 0o644); err != nil {
		t.Fatal(err)
	}
	hub := filepath.Join(home, ".agents", "mcp.json")
	if err := os.WriteFile(hub, []byte(`{"mcpServers":{"ctx":{"command":"npx","args":["-y","ctx"]}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".agents", "AGENTS.md"), []byte("user rules"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := core.SaveHooksFile(&core.HooksFile{Version: 1, Hooks: map[string]core.Hook{
		"greet": {Event: "SessionStart", Handler: core.HookHandler{Command: "echo hi"}},
	}}); err != nil {
		t.Fatal(err)
	}
	tr, _ := core.LoadTrust()
	if hubF, err := core.LoadHooksFile(); err == nil {
		for id, h := range hubF.Hooks {
			if err := tr.Approve("user", id, core.HookHash(id, h)); err != nil {
				t.Fatal(err)
			}
		}
	}

	doc := reflectCLIAdd(t, target)
	if doc.DryRun {
		t.Error("add ran dry")
	}
	if len(doc.Applied) == 0 {
		t.Error("add applied nothing")
	}
	kinds := map[string]bool{}
	for _, a := range doc.Actions {
		kinds[a.Kind] = true
	}
	for _, want := range []string{"reflect_link_skill", "reflect_write_mcp", "reflect_write_instructions"} {
		if !kinds[want] {
			t.Errorf("add planned no %s: %+v", want, doc.Actions)
		}
	}
	if doc.Hooks == nil || len(doc.Hooks.Actions) == 0 {
		t.Errorf("add planned no hooks: %+v", doc.Hooks)
	}
	if _, err := os.Lstat(filepath.Join(target, "skills", "alpha")); err != nil {
		t.Errorf("alpha is not there: %v", err)
	}

	if out, err := runCLI(t, "reflect", "list", "--json"); err != nil {
		t.Fatal(err)
	} else {
		var list reflectListDocument
		if err := unmarshalDoc(t, out, &list); err != nil {
			t.Fatal(err)
		}
		if len(list.Reflections) != 1 || list.Reflections[0].Target == "" {
			t.Fatalf("list: %+v", list)
		}
	}

	// The source gained a skill and a server; sync carries both over.
	if err := os.MkdirAll(filepath.Join(skills, "gamma"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skills, "gamma", "SKILL.md"), []byte("---\nname: gamma\n---\nnew"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hub, []byte(`{"mcpServers":{"ctx":{"command":"npx","args":["-y","ctx"]},"zzz":{"url":"https://x.example/sse"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := runCLI(t, "reflect", "sync", target, "--json")
	if err := ExitCode(err); err != 0 {
		t.Fatalf("sync: %v\n%s", err, out)
	}
	var synced reflectAppliedDocument
	if err := unmarshalDoc(t, out, &synced); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(target, "skills", "gamma")); err != nil {
		t.Errorf("gamma is not there: %v", err)
	}
	if mcp, err := os.ReadFile(filepath.Join(target, ".mcp.json")); err != nil || !strings.Contains(string(mcp), "zzz") {
		t.Errorf("zzz is not in the target: %s %v", mcp, err)
	}

	// reflect sync without a target refreshes every reflection.
	out, err = runCLI(t, "reflect", "sync", "--json")
	if err := ExitCode(err); err != 0 {
		t.Fatalf("sync all: %v\n%s", err, out)
	}
	var all reflectSyncAllDocument
	if err := unmarshalDoc(t, out, &all); err != nil {
		t.Fatal(err)
	}
	if len(all.Targets) != 1 {
		t.Fatalf("sync all targets: %+v", all)
	}

	// Removal needs --yes off a TTY, then undoes what reflect wrote.
	if _, err := runCLI(t, "reflect", "remove", target, "--json"); ExitCode(err) != ExitNeedsConfirm {
		t.Fatalf("remove without --yes: %v", err)
	}
	out, err = runCLI(t, "reflect", "remove", target, "--yes", "--json")
	if err := ExitCode(err); err != 0 {
		t.Fatalf("remove: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(target, ".mcp.json")); !os.IsNotExist(err) {
		t.Errorf(".mcp.json survived: %v", err)
	}
	if _, err := os.Stat(filepath.Join(target, "skills", "alpha")); !os.IsNotExist(err) {
		t.Errorf("the link survived: %v", err)
	}
	out, err = runCLI(t, "reflect", "list", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var empty reflectListDocument
	if err := unmarshalDoc(t, out, &empty); err != nil {
		t.Fatal(err)
	}
	if len(empty.Reflections) != 0 {
		t.Fatalf("list after remove: %+v", empty)
	}
	if _, err := runCLI(t, "reflect", "remove", target, "--yes", "--json"); ExitCode(err) != ExitUnavailable {
		t.Fatalf("double remove: %v", err)
	}
}

func TestReflectKeepSourceNeedsYes(t *testing.T) {
	home, target := reflectCLIHome(t)
	skills := filepath.Join(home, ".agents", "skills")
	if err := os.MkdirAll(filepath.Join(skills, "alpha"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skills, "alpha", "SKILL.md"), []byte("---\nname: alpha\n---\nsource"), 0o644); err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(target, "skills", "alpha")
	if err := os.MkdirAll(own, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(own, "SKILL.md"), []byte("---\nname: alpha\n---\nbot's own"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := runCLI(t, "reflect", "add", target, "--on-conflict", "keep-source", "--json"); ExitCode(err) != ExitNeedsConfirm {
		t.Fatalf("keep-source without --yes: %v", err)
	}
	out, err := runCLI(t, "reflect", "add", target, "--on-conflict", "keep-source", "--yes", "--json")
	if err := ExitCode(err); err != 0 {
		t.Fatalf("keep-source with --yes: %v\n%s", err, out)
	}
	body, err := os.ReadFile(filepath.Join(own, "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "source") {
		t.Errorf("keep-source did not overwrite: %s", body)
	}
}
