package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTheUserLockWithAGitLoginIsPrivate(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", "")
	path := LockPath(ScopeUser, home)
	private := func(when string) {
		t.Helper()
		st, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("%s: the lock is %o", when, st.Mode().Perm())
		}
	}
	entry := LockEntry{SourceType: "git", SourceURL: "https://me:tok3n@example.com/r.git"}
	if err := RecordOrigin(path, "a", entry); err != nil {
		t.Fatal(err)
	}
	private("new file")
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	ReadLock(ScopeUser, home)
	private("read of an old file")
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := RecordOrigin(path, "b", entry); err != nil {
		t.Fatal(err)
	}
	private("rewrite")

	project := filepath.Join(home, projectLockName)
	if err := RecordOrigin(project, "a", LockEntry{SourceType: "git"}); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(project); st.Mode().Perm() != 0o644 {
		t.Fatalf("the project lock is %o", st.Mode().Perm())
	}
}
