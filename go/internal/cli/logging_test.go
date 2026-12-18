package cli

import (
	"bytes"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ngosangns/synca/go/internal/logx"
)

func envMap(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestConfigureLoggingStripsFlags(t *testing.T) {
	defer logx.Setup(slog.LevelWarn, os.Stderr, "")
	var buf bytes.Buffer
	got, err := configureLogging([]string{"--debug", "skills", "--log-level=info", "list", "--log-file", filepath.Join(t.TempDir(), "l.log"), "--json", "--", "--verbose"}, envMap(nil), &buf)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"skills", "list", "--json", "--", "--verbose"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("args = %v, want %v", got, want)
	}
	logx.Debug("d")
	logx.Info("i")
	if !strings.Contains(buf.String(), "level=INFO") || strings.Contains(buf.String(), "level=DEBUG") {
		t.Errorf("--log-level=info should beat --debug: %q", buf.String())
	}
}

func TestConfigureLoggingErrors(t *testing.T) {
	defer logx.Setup(slog.LevelWarn, os.Stderr, "")
	if _, err := configureLogging([]string{"--log-level"}, envMap(nil), io.Discard); err == nil {
		t.Error("missing value accepted")
	}
	if _, err := configureLogging([]string{"--log-level", "loud"}, envMap(nil), io.Discard); err == nil {
		t.Error("bad level accepted")
	}
}

func TestConfigureLoggingEnv(t *testing.T) {
	defer logx.Setup(slog.LevelWarn, os.Stderr, "")
	var buf bytes.Buffer
	if _, err := configureLogging(nil, envMap(map[string]string{"SYNCA_DEBUG": "1"}), &buf); err != nil {
		t.Fatal(err)
	}
	logx.Debug("from env")
	if !strings.Contains(buf.String(), "from env") {
		t.Errorf("SYNCA_DEBUG did not enable debug: %q", buf.String())
	}
}

// Debug logging goes to stderr only: --json on stdout must stay one valid document.
func TestDebugDoesNotPolluteStdout(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SYNCA_HOME", home)
	run := func(extra ...string) (string, string) {
		so, sw, _ := os.Pipe()
		eo, ew, _ := os.Pipe()
		oldO, oldE := os.Stdout, os.Stderr
		os.Stdout, os.Stderr = sw, ew
		err := Run(append([]string{"skills", "list", "--json", "--cwd", home}, extra...))
		os.Stdout, os.Stderr = oldO, oldE
		sw.Close()
		ew.Close()
		if err != nil {
			t.Fatal(err)
		}
		a, _ := io.ReadAll(so)
		b, _ := io.ReadAll(eo)
		return string(a), string(b)
	}
	plain, plainErr := run()
	dbg, dbgErr := run("--debug")
	if plain != dbg {
		t.Errorf("stdout changed under --debug:\n%q\n%q", plain, dbg)
	}
	if plainErr != "" {
		t.Errorf("default run wrote to stderr: %q", plainErr)
	}
	if !strings.Contains(dbgErr, "command start") || !strings.Contains(dbgErr, "command done") {
		t.Errorf("debug stderr lacks command logs: %q", dbgErr)
	}
	if strings.Contains(dbg, "level=") {
		t.Errorf("log leaked to stdout: %q", dbg)
	}
}
