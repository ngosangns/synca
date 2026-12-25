package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// backupsHold reports whether some backup of any kind has exactly body.
func backupsHold(body string) bool {
	found := false
	_ = filepath.WalkDir(filepath.Join(HomeDir(), ".local", "state", "synca"), func(p string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			b, _ := os.ReadFile(p)
			found = found || string(b) == body
		}
		return nil
	})
	return found
}

// One sync writes an agent config once per server. The file the person had
// before the run must survive that many writes of its backup list.
func TestBackupsKeepTheFileFromBeforeALargeSync(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	var hub []string
	for i := 0; i < hookBackupKeep+5; i++ {
		hub = append(hub, fmt.Sprintf(`"s%02d":{"command":"new"}`, i))
	}
	original := `{"mcpServers":{"s00":{"command":"mine","env":{"TOKEN":"only-copy"}}}}`
	for path, body := range map[string]string{
		".synca/local/mcp.json": `{"mcpServers":{` + strings.Join(hub, ",") + `}}`,
		".cursor/mcp.json":      original,
	} {
		p := filepath.Join(home, path)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	plan, err := PlanSyncMcp(ScopeUser, home, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if log, err := ApplyPlan(plan, home, ScopeUser, NewDecisions(ConflictKeepSource)); err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(log, "\n"))
	}
	if !backupsHold(original) {
		t.Fatal("the config from before the sync is in no backup")
	}
}
