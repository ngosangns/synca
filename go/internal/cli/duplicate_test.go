package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDoctorReportsDuplicatesJSON(t *testing.T) {
	home := setHome(t)
	hub := filepath.Join(home, ".agents", "skills")
	writeFile(t, filepath.Join(hub, "alpha", "SKILL.md"), "---\nname: alpha\n---\nhub\n")
	writeFile(t, filepath.Join(home, ".zcode", "skills", "zcode-only", "SKILL.md"), "---\nname: zcode-only\n---\nown\n")
	if err := os.Symlink(filepath.Join(hub, "alpha"), filepath.Join(home, ".zcode", "skills", "alpha")); err != nil {
		t.Fatal(err)
	}

	text, err := runCLI(t, "doctor")
	code, stderr := statusOf(t, err)
	if code != 8 || stderr != "" || !strings.Contains(text, "duplicate zcode alpha ") {
		t.Fatalf("code %d stderr %q text %q err %v", code, stderr, text, err)
	}
	out, err := runCLI(t, "doctor", "--json")
	code, stderr = statusOf(t, err)
	if code != 8 || stderr != "" {
		t.Fatalf("json code %d stderr %q", code, stderr)
	}
	doc := decodeOne(t, out).(map[string]any)
	mustValidate(t, "doctor.json", doc)
	if doc["ok"] != false {
		t.Fatalf("ok with duplicates: %s", out)
	}
	dups := doc["duplicates"].([]any)
	if len(dups) != 1 {
		t.Fatalf("duplicates: %s", out)
	}
	d := dups[0].(map[string]any)
	if d["agent"] != "zcode" || d["skill"] != "alpha" || d["hub"] == "" || d["reason"] == "" {
		t.Fatalf("duplicate fields: %s", out)
	}

	// Removing the link clears the finding; the ZCode-only skill is never named.
	if err := os.Remove(filepath.Join(home, ".zcode", "skills", "alpha")); err != nil {
		t.Fatal(err)
	}
	out, err = runCLI(t, "doctor", "--json")
	if err != nil {
		t.Fatal(err)
	}
	doc = decodeOne(t, out).(map[string]any)
	mustValidate(t, "doctor.json", doc)
	if doc["ok"] != true || len(doc["duplicates"].([]any)) != 0 {
		t.Fatalf("after removing the link: %s", out)
	}
}
