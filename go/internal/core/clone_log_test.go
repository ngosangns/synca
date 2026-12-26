package core

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/ngosangns/synca/go/internal/logx"
)

// A token in a Git URL is often the user name, with no password to mask.
func TestDebugLogHasNoGitLogin(t *testing.T) {
	var out bytes.Buffer
	logx.Setup(logx.LevelTrace, &out, "")
	defer logx.Setup(logx.LevelTrace+100, os.Stderr, "")
	_, _ = CloneRepo("https://plain-token-1234@127.0.0.1:1/o/r.git", "")
	if !strings.Contains(out.String(), "git clone") {
		t.Fatalf("nothing logged: %q", out.String())
	}
	if strings.Contains(out.String(), "plain-token-1234") {
		t.Errorf("the log holds the login:\n%s", out.String())
	}
}
