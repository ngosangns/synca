package cli

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Every command that needs an argument says how to call it, in text and in
// JSON, and writes nothing.
func TestMissingArgumentsExit2(t *testing.T) {
	home := setHome(t)
	for _, line := range []string{
		"skills install", "skills remove", "skills search", "skills info", "skills audit",
		"skills use", "skills discover", "skills init", "skills browse extra", "skills official extra",
		"skills restore --purge", "skills frobnicate",
		"mcp add", "mcp remove", "mcp search", "mcp info", "mcp install",
		"mcp browse extra", "mcp update --version 1", "mcp update --arg x", "mcp frobnicate",
		"mcp probe --timeout 0", "mcp probe --timeout 121", "mcp probe --timeout soon",
		"hooks add", "hooks add h --event Stop", "hooks add h --command x", "hooks remove", "hooks trust", "hooks untrust",
		"hooks add h --event Stop --command x --timeout soon", "hooks frobnicate",
		"provider", "provider clear", "provider frobnicate x",
		"sync everything", "sync all --on-conflict maybe", "sync hooks --on-conflict keep-newest",
		"skill install a b", "skill check extra", "skill frobnicate",
		"nonsense",
	} {
		args := strings.Fields(line)
		_, err := runCLI(t, args...)
		if code := exitOf(err); code != ExitUsage {
			t.Errorf("%s: exit %d (%v)", line, code, err)
		}
		out, err := runCLI(t, append(args, "--json")...)
		if code := exitOf(err); code != ExitUsage || !strings.Contains(out, `"usage"`) {
			t.Errorf("%s --json: exit %d %s", line, code, out)
		}
	}
	if files := homeFiles(t, home); len(files) != 0 {
		t.Errorf("wrote %v", files)
	}
}

// A version belongs to one server: without a name it would be applied to every
// server installed from the registry.
func TestMcpUpdateVersionNeedsOneName(t *testing.T) {
	setHome(t)
	for _, line := range []string{"mcp update --version 1.0.0", "mcp update a b --version 1.0.0"} {
		_, err := runCLI(t, strings.Fields(line)...)
		if code := exitOf(err); code != ExitUsage {
			t.Errorf("%s: exit %d (%v)", line, code, err)
		}
	}
}

// A registry that is down, rate limiting or answering junk gives a JSON error
// with a status that is not success, for every command that asks it.
func TestRegistryOutages(t *testing.T) {
	for name, handler := range map[string]http.HandlerFunc{
		"down":         func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) },
		"rate limited": func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("Retry-After", "1"); w.WriteHeader(http.StatusTooManyRequests) },
		"junk":         func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>")) },
		"denied":       func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) },
	} {
		t.Run(name, func(t *testing.T) {
			home := setHome(t)
			srv := httptest.NewServer(handler)
			defer srv.Close()
			for _, key := range []string{"SKILLS_API_URL", "SKILLS_DOWNLOAD_URL", "MCP_REGISTRY_URL", "GITHUB_API_URL"} {
				t.Setenv(key, srv.URL)
			}
			t.Setenv("SKILLS_API_TOKEN", "t")
			t.Setenv("MCP_REGISTRY_TOKEN", "")
			for _, line := range []string{
				"skills search pdf", "skills browse", "skills official", "skills info a/b/c", "skills audit a/b/c",
				"mcp search x", "mcp browse", "mcp info io.x/y", "mcp install io.x/y",
			} {
				out, err := runCLI(t, append(strings.Fields(line), "--json")...)
				if exitOf(err) == 0 || !strings.Contains(out, `"error"`) {
					t.Errorf("%s: exit %d %s", line, exitOf(err), out)
				}
			}
			if files := homeFiles(t, home); len(files) != 0 {
				t.Errorf("wrote %v", files)
			}
		})
	}
}

// When synca cannot take its lock or back a file up, every command that writes
// fails and the files stay as they were.
func TestWritingCommandsFailWhenStateCannotBeWritten(t *testing.T) {
	home := contractHome(t)
	writeFile(t, filepath.Join(home, ".cursor", "mcp.json"), `{"mcpServers":{"mine":{"command":"x"}}}`)
	writeFile(t, filepath.Join(home, ".local", "state", "synca"), "not a folder")
	before := map[string]string{}
	for _, path := range homeFiles(t, home) {
		if st, err := os.Lstat(path); err == nil && st.Mode().IsRegular() {
			before[path] = mustRead(t, path)
		}
	}
	for _, line := range []string{
		"skills remove alpha", "mcp add new --command /bin/echo", "mcp remove demo",
		"sync all", "sync skills", "sync mcp", "provider clear cursor --yes --all-mcp",
		"hooks add h --event Stop --command true",
	} {
		_, err := runCLI(t, strings.Fields(line)...)
		if exitOf(err) == 0 {
			t.Errorf("%s: succeeded", line)
		}
		for path, body := range before {
			if got, readErr := os.ReadFile(path); readErr != nil || string(got) != body {
				t.Fatalf("%s: changed %s: %v", line, path, readErr)
			}
		}
	}
}

func TestCountsAreShortened(t *testing.T) {
	for n, want := range map[int]string{0: "0", 999: "999", 1000: "1K", 1250: "1.2K", 3_000_000: "3M", 2_440_000: "2.4M"} {
		if got := fmtInstalls(n); got != want {
			t.Errorf("installs %d: %s", n, got)
		}
	}
	for n, want := range map[int]string{0: "≈0", 820: "≈820", 1200: "≈1.2k", 2000: "≈2k", 2_400_000: "≈2.4M"} {
		if got := fmtTokens(n); got != want {
			t.Errorf("tokens %d: %s", n, got)
		}
	}
}

// The text listing of one registry server shows everything a person needs to
// decide, and the next page command for a long list.
func TestMcpInfoAndNextPageText(t *testing.T) {
	mcpRegistry(t, func(w http.ResponseWriter, r *http.Request) {
		server := `{"server":{"name":"io.x/y","title":"Why","description":"Does y","version":"2.0.0","websiteUrl":"https://y.example","repository":{"url":"https://github.com/x/y","source":"github"},"packages":[{"registryType":"npm","identifier":"@x/y","version":"2.0.0","transport":{"type":"stdio"},"environmentVariables":[{"name":"Y_TOKEN"}]}],"remotes":[{"type":"sse","url":"https://{host}/sse","variables":{"host":{}}}]},"_meta":{}}`
		if strings.HasPrefix(r.URL.Path, "/v0.1/servers/") {
			_, _ = w.Write([]byte(server))
			return
		}
		_, _ = w.Write([]byte(`{"servers":[` + server + `],"metadata":{"nextCursor":"a b"}}`))
	})
	out, err := runCLI(t, "mcp", "info", "io.x/y")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"io.x/y  2.0.0  Why", "Does y", "repository https://github.com/x/y", "website https://y.example", "package npm @x/y", "env Y_TOKEN", "remote sse https://{host}/sse", "variables host"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	for line, want := range map[string]string{"mcp browse": "next: synca mcp browse --cursor \"a b\"", "mcp search y": "next: synca mcp search <query> --cursor \"a b\""} {
		out, err := runCLI(t, strings.Fields(line)...)
		if err != nil || !strings.Contains(out, want) {
			t.Errorf("%s: %v\n%s", line, err, out)
		}
	}
}
