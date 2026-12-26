package core

import (
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A login typed into a Git or catalog URL must not come back in messages,
// lists or a project's lock file, which is committed.
func TestURLLoginsAreNotRepeated(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SYNCA_NO_REGISTRY", "1")
	// No credential helper: macOS sets one that opens the keychain.
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	const secret = "hunter2value"

	for _, src := range []string{"https://bob:" + secret + "@127.0.0.1:1/x.git", "https://" + secret + "@127.0.0.1:1/x.git"} {
		if _, err := ResolveSkillSource(src); err == nil || strings.Contains(err.Error(), secret) {
			t.Errorf("clone error: %v", err)
		}
	}
	if _, err := LoadMcpCatalog("http://127.0.0.1:1/c?token=" + secret); err == nil || strings.Contains(err.Error(), secret) {
		t.Errorf("catalog error: %v", err)
	}

	// A real clone over http, from a repository served as plain files.
	work := filepath.Join(t.TempDir(), "work")
	writeFile(t, filepath.Join(work, "SKILL.md"), "---\nname: demo\n---\nx")
	served := t.TempDir()
	for _, args := range [][]string{
		{"-C", work, "init", "-q"}, {"-C", work, "add", "."},
		{"-C", work, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "commit", "-qm", "x"},
		{"clone", "-q", "--bare", work, filepath.Join(served, "demo.git")},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	backend, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(&cgi.Handler{
		Path: filepath.Join(strings.TrimSpace(string(backend)), "git-http-backend"),
		Env:  []string{"GIT_PROJECT_ROOT=" + served, "GIT_HTTP_EXPORT_ALL=1"},
	})
	defer srv.Close()
	source := strings.Replace(srv.URL, "http://", "http://bob:"+secret+"@", 1) + "/demo.git"

	project := t.TempDir()
	if err := os.Mkdir(filepath.Join(project, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, scope := range []Scope{ScopeUser, ScopeProject} {
		plan, log, err := InstallSkill(scope, project, source, nil, false)
		if err != nil {
			t.Fatal(err)
		}
		if text := strings.Join(append(plan.Notes, log...), "\n"); strings.Contains(text, secret) {
			t.Errorf("%s install says %s", scope, text)
		}
		for _, s := range ScanSkills(scope, project) {
			if s.Source != nil && strings.Contains(*s.Source, secret) {
				t.Errorf("%s list says %s", scope, *s.Source)
			}
		}
	}
	lock, err := os.ReadFile(filepath.Join(project, projectLockName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(lock), secret) {
		t.Errorf("the project's lock file holds the login:\n%s", lock)
	}
	if e := ReadLock(ScopeUser, "")["demo"]; e.SkillPath != "SKILL.md" || e.FolderHash == "" {
		t.Errorf("the lock cannot find the skill again: %+v", e)
	}
	// The user's own lock keeps it: `skills update` clones with it.
	if got := ReadLock(ScopeUser, "")["demo"].SourceURL; got != source {
		t.Errorf("user lock URL is %q", got)
	}
}
