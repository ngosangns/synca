package logx

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestResolveLevel(t *testing.T) {
	cases := []struct {
		name string
		o    Options
		env  map[string]string
		want slog.Level
		file string
		err  bool
	}{
		{"default", Options{}, nil, slog.LevelWarn, "", false},
		{"verbose", Options{Verbose: true}, nil, slog.LevelInfo, "", false},
		{"debug flag", Options{Debug: true}, nil, slog.LevelDebug, "", false},
		{"level flag wins", Options{Level: "trace", Debug: true}, map[string]string{EnvLevel: "off"}, LevelTrace, "", false},
		{"SYNCA_LOG", Options{}, map[string]string{EnvLevel: "info"}, slog.LevelInfo, "", false},
		{"SYNCA_DEBUG", Options{}, map[string]string{EnvDebug: "1"}, slog.LevelDebug, "", false},
		{"SYNCA_DEBUG zero", Options{}, map[string]string{EnvDebug: "0"}, slog.LevelWarn, "", false},
		{"SYNCA_LOG over SYNCA_DEBUG", Options{}, map[string]string{EnvLevel: "error", EnvDebug: "1"}, slog.LevelError, "", false},
		{"flag over env", Options{Verbose: true}, map[string]string{EnvLevel: "error"}, slog.LevelInfo, "", false},
		{"off", Options{Level: "off"}, nil, levelOff, "", false},
		{"file env", Options{}, map[string]string{EnvFile: "/tmp/x.log"}, slog.LevelWarn, "/tmp/x.log", false},
		{"file flag over env", Options{File: "/a"}, map[string]string{EnvFile: "/b"}, slog.LevelWarn, "/a", false},
		{"bad flag", Options{Level: "loud"}, nil, slog.LevelWarn, "", true},
		{"bad env", Options{}, map[string]string{EnvLevel: "loud"}, slog.LevelWarn, "", true},
	}
	for _, c := range cases {
		got, file, err := Resolve(c.o, env(c.env))
		if (err != nil) != c.err {
			t.Fatalf("%s: err = %v", c.name, err)
		}
		if err == nil && (got != c.want || file != c.file) {
			t.Errorf("%s: got %v %q, want %v %q", c.name, got, file, c.want, c.file)
		}
	}
}

func TestSetupFiltersByLevel(t *testing.T) {
	var buf bytes.Buffer
	Setup(slog.LevelInfo, &buf, "")
	Debug("hidden")
	Info("shown")
	out := buf.String()
	if strings.Contains(out, "hidden") || !strings.Contains(out, "shown") {
		t.Fatalf("level filter wrong: %q", out)
	}
	buf.Reset()
	Setup(LevelTrace, &buf, "")
	Trace("tr")
	if !strings.Contains(buf.String(), "level=TRACE") {
		t.Fatalf("trace not labelled: %q", buf.String())
	}
	buf.Reset()
	Setup(levelOff, &buf, "")
	Error("nope")
	if buf.Len() != 0 {
		t.Fatalf("off wrote %q", buf.String())
	}
	Setup(slog.LevelWarn, os.Stderr, "")
}

func TestRedact(t *testing.T) {
	secrets := []string{
		"Authorization: Bearer abc123def456",
		"curl -H 'Authorization: Basic dXNlcjpwYXNz'",
		"https://user:hunter2@example.com/x",
		"run --token=s3cr3tvalue now",
		"run --api-key s3cr3tvalue now",
		"GITHUB_TOKEN=ghp_abcdefghijklmnopqrstuvwxyz0123456789",
		"https://x.test/a?access_token=zzz111&b=1",
		"sk-abcdefghijklmnopqrstuvwxyz",
		"Bearer abcdefghijkl",
	}
	for _, s := range secrets {
		got := Redact(s)
		for _, bad := range []string{"abc123def456", "dXNlcjpwYXNz", "hunter2", "s3cr3tvalue", "ghp_abcdef", "zzz111", "sk-abcdef", "abcdefghijkl"} {
			if strings.Contains(got, bad) {
				t.Errorf("Redact(%q) leaked %q: %q", s, bad, got)
			}
		}
		if !strings.Contains(got, Mask) {
			t.Errorf("Redact(%q) = %q has no mask", s, got)
		}
	}
	if got := Redact("synca skills list --scope user"); got != "synca skills list --scope user" {
		t.Errorf("plain text changed: %q", got)
	}
}

func TestLogRedactsAttrsAndErrors(t *testing.T) {
	var buf bytes.Buffer
	Setup(slog.LevelDebug, &buf, "")
	defer Setup(slog.LevelWarn, os.Stderr, "")
	Debug("hello", "token", "supersecret", "Authorization", "Bearer xyz", "prompt", "my private prompt",
		"url", "https://u:pw123@h.test/p", "err", http.ErrAbortHandler, "ok", "visible")
	out := buf.String()
	for _, bad := range []string{"supersecret", "Bearer xyz", "private prompt", "pw123"} {
		if strings.Contains(out, bad) {
			t.Errorf("leaked %q in %q", bad, out)
		}
	}
	if !strings.Contains(out, "ok=visible") {
		t.Errorf("non-secret attr lost: %q", out)
	}
}

func TestFileLogAndRotation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "synca.log")
	var buf bytes.Buffer
	Setup(slog.LevelDebug, &buf, path)
	Debug("to file", "n", 1)
	Close()
	b, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(b), "to file") {
		t.Fatalf("file log: %v %q", err, b)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", st.Mode())
	}
	if err := os.WriteFile(path, make([]byte, MaxFileSize+1), 0o600); err != nil {
		t.Fatal(err)
	}
	Setup(slog.LevelDebug, &buf, path)
	Debug("fresh")
	Close()
	if _, err := os.Stat(path + ".1"); err != nil {
		t.Errorf("no rotated file: %v", err)
	}
	if st, _ := os.Stat(path); st.Size() > 1000 {
		t.Errorf("file not truncated by rotation: %d", st.Size())
	}
	Setup(slog.LevelWarn, os.Stderr, "")
}

func TestTransportLogsWithoutQueryOrHeaders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	defer srv.Close()
	var buf bytes.Buffer
	Setup(slog.LevelDebug, &buf, "")
	defer Setup(slog.LevelWarn, os.Stderr, "")
	req, _ := http.NewRequest("GET", srv.URL+"/p?secret=q1", nil)
	req.Header.Set("Authorization", "Bearer hdr-secret-value")
	resp, err := (&http.Client{Transport: Transport(nil)}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	out := buf.String()
	if !strings.Contains(out, "status=204") || !strings.Contains(out, "path=/p") {
		t.Errorf("missing fields: %q", out)
	}
	if strings.Contains(out, "q1") || strings.Contains(out, "hdr-secret") {
		t.Errorf("leaked: %q", out)
	}
}
