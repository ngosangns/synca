package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDoctorAppPreferencesProject(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS defaults integration")
	}
	setHome(t)
	bin := t.TempDir()
	script := "#!/bin/sh\n[ \"$1\" = read ] && [ \"$3\" = synca.disabledProviders ] || exit 2\ncase \"$2\" in\n synca-app) [ \"$APP_PRESENT\" = 1 ] || exit 1; printf '%s' \"$APP_VALUE\";;\n com.ngosangns.synca) [ \"$GPUI_PRESENT\" = 1 ] || exit 1; printf '%s' \"$GPUI_VALUE\";;\n *) exit 3;;\nesac\n"
	if err := os.WriteFile(filepath.Join(bin, "defaults"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	project := t.TempDir()
	if err := os.Mkdir(filepath.Join(project, ".git"), 0755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(project, ".synca", "local", "skills", "deploy-spa-workers", "SKILL.md"), "---\nname: deploy-spa-workers\n---\n# Deploy\n")
	for _, agent := range []string{"cursor", "devin", "grok", "claude", "kiro", "opencode"} {
		if err := os.MkdirAll(filepath.Join(project, "."+agent, "skills"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	previous, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(project); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(previous) })
	check := func(args []string, want, absent []string) {
		t.Helper()
		out, err := runCLI(t, args...)
		code, _ := statusOf(t, err)
		if code != 8 {
			t.Fatalf("code %d output %q", code, out)
		}
		for _, item := range want {
			if !strings.Contains(out, item) {
				t.Fatalf("missing %q in %q", item, out)
			}
		}
		for _, item := range absent {
			if strings.Contains(out, item) {
				t.Fatalf("unexpected %q in %q", item, out)
			}
		}
	}
	args := []string{"doctor", "--scope", "project"}
	t.Setenv("APP_PRESENT", "1")
	t.Setenv("APP_VALUE", "(\n cursor,\n devin,\n grok\n)")
	t.Setenv("GPUI_PRESENT", "1")
	t.Setenv("GPUI_VALUE", "(\n claude\n)")
	check(args, []string{"missing claude ", "missing kiro ", "missing opencode "}, []string{"missing cursor ", "missing devin ", "missing grok "})
	jsonOut, jsonErr := runCLI(t, "doctor", "--scope", "project", "--json")
	jsonCode, _ := statusOf(t, jsonErr)
	if jsonCode != 8 {
		t.Fatalf("JSON code %d: %s", jsonCode, jsonOut)
	}
	doc := decodeOne(t, jsonOut).(map[string]any)
	mustValidate(t, "doctor.json", doc)
	for _, issue := range doc["missing"].([]any) {
		agent := issue.(map[string]any)["agent"].(string)
		if agent == "grok" || agent == "devin" || agent == "cursor" {
			t.Fatalf("disabled agent in JSON: %s", jsonOut)
		}
	}
	check(append(append([]string{}, args...), "--agents", "grok"), []string{"missing grok "}, []string{"missing claude ", "missing cursor "})
	t.Setenv("APP_VALUE", "(\n)")
	check(args, []string{"missing grok ", "missing claude "}, nil)
	t.Setenv("APP_PRESENT", "0")
	check(args, []string{"missing grok "}, []string{"missing claude "})
	t.Setenv("GPUI_PRESENT", "0")
	check(args, []string{"missing grok ", "missing claude "}, nil)
	t.Setenv("APP_PRESENT", "1")
	t.Setenv("APP_VALUE", "(\n grok,\n devin,\n kiro,\n opencode,\n claude,\n cursor\n)")
	out, err := runCLI(t, args...)
	if err != nil || out != "doctor project: clean\n" {
		t.Fatalf("all disabled: %q %v", out, err)
	}
	writeFile(t, filepath.Join(project, ".agents", "mcp.json"), "invalid")
	check(args, []string{"mcp agents "}, nil)
}
