package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// install lays out a 1.0.0 install under a fresh home: a versioned binary and
// the command link to it.
func install(t *testing.T) (home, exe, link string) {
	t.Helper()
	home = t.TempDir()
	layout := layoutFromHome(home)
	exe, link = layout.versioned("1.0.0"), layout.link
	for _, dir := range []string{layout.dir, filepath.Dir(link)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(exe, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../share/synca/bin/synca-1.0.0", link); err != nil {
		t.Fatal(err)
	}
	return home, exe, link
}

func release11(payload string) string {
	sum := sha256.Sum256([]byte(payload))
	return releaseJSON("v1.1.0", "synca-v1.1.0-darwin-arm64", uint64(len(payload)), "sha256:"+hex.EncodeToString(sum[:]), false, false)
}

type hookTransport struct {
	latest   string
	fetchErr error
	download func(dest string) error
}

func (h hookTransport) FetchLatest(context.Context) (string, error)             { return h.latest, h.fetchErr }
func (h hookTransport) Download(_ context.Context, _, d string, _ uint64) error { return h.download(d) }

func write(body string) func(string) error {
	return func(dest string) error { return os.WriteFile(dest, []byte(body), 0o644) }
}

func runUpdate(home, exe string, transport ReleaseTransport, smoke func(string) (string, error), args ...string) (int, string) {
	var out, errOut strings.Builder
	err := Run(context.Background(), Options{
		Args: args, Version: "1.0.0", Home: home, CurrentExe: exe,
		PlatformSupported: boolPtr(true), Transport: transport, Smoke: smoke,
		Stdout: &out, Stderr: &errOut,
	})
	return ExitCode(err), out.String() + errOut.String()
}

// Every way an update can fail must leave the old command working and no
// half-downloaded file behind.
func TestFailedUpdateKeepsTheOldInstall(t *testing.T) {
	good := func(string) (string, error) { return "1.1.0", nil }
	body := release11("new")
	for _, c := range []struct {
		name      string
		transport hookTransport
		smoke     func(string) (string, error)
		says      string
	}{
		{"rate limit", hookTransport{fetchErr: &FetchError{Status: 403}}, good, "rate limit"},
		{"server error", hookTransport{fetchErr: &FetchError{Status: 500}}, good, "HTTP 500"},
		{"not json", hookTransport{latest: "<html>"}, good, "not valid JSON"},
		{"download cut", hookTransport{latest: body, download: func(d string) error {
			_ = os.WriteFile(d, []byte("n"), 0o644)
			return &FetchError{Message: "download failed: unexpected EOF"}
		}}, good, "unexpected EOF"},
		{"short file", hookTransport{latest: body, download: write("ne")}, good, "size mismatch"},
		{"new binary does not start", hookTransport{latest: body, download: write("new")},
			func(string) (string, error) { return "", errors.New("smoke test failed (exit 1)") }, "smoke test failed"},
		{"new binary is another version", hookTransport{latest: body, download: write("new")},
			func(string) (string, error) { return "1.0.9", nil }, "expected synca 1.1.0"},
	} {
		t.Run(c.name, func(t *testing.T) {
			home, exe, link := install(t)
			code, said := runUpdate(home, exe, c.transport, c.smoke)
			if code != 1 || !strings.Contains(said, c.says) {
				t.Fatalf("code %d, said %q", code, said)
			}
			assertOldInstall(t, exe, link)
		})
	}
}

func assertOldInstall(t *testing.T, exe, link string) {
	t.Helper()
	if data, err := os.ReadFile(link); err != nil || string(data) != "old" {
		t.Fatalf("the command now reads %q, %v", data, err)
	}
	entries, err := os.ReadDir(filepath.Dir(exe))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != "synca-1.0.0" && e.Name() != ".update.lock" {
			t.Fatalf("left behind %s", e.Name())
		}
	}
}

func TestUpdateStopsWhenTheCommandChangedUnderIt(t *testing.T) {
	home, exe, link := install(t)
	transport := hookTransport{latest: release11("new"), download: func(dest string) error {
		// Someone else installs while this run downloads.
		if err := os.Remove(link); err != nil {
			return err
		}
		if err := os.WriteFile(link, []byte("theirs"), 0o755); err != nil {
			return err
		}
		return os.WriteFile(dest, []byte("new"), 0o644)
	}}
	code, said := runUpdate(home, exe, transport, func(string) (string, error) { return "1.1.0", nil })
	if code != 1 || !strings.Contains(said, "changed while updating") {
		t.Fatalf("code %d, said %q", code, said)
	}
	if data, _ := os.ReadFile(link); string(data) != "theirs" {
		t.Fatalf("their install was replaced by %q", data)
	}
	if _, err := os.Lstat(layoutFromHome(home).versioned("1.1.0")); !os.IsNotExist(err) {
		t.Fatal("the unused download stayed")
	}
}

// Installs older than the versioned layout are a plain file at ~/.local/bin.
func TestUpdateFromAPlainFileInstallKeepsTheOldBinary(t *testing.T) {
	home := t.TempDir()
	layout := layoutFromHome(home)
	if err := os.MkdirAll(filepath.Dir(layout.link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(layout.link, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	transport := hookTransport{latest: release11("new"), download: write("new")}
	code, said := runUpdate(home, layout.link, transport, func(string) (string, error) { return "1.1.0", nil })
	if code != 0 {
		t.Fatalf("code %d, said %q", code, said)
	}
	if data, _ := os.ReadFile(layout.link); string(data) != "new" {
		t.Fatalf("command reads %q", data)
	}
	kept, _ := filepath.Glob(filepath.Join(layout.dir, "synca-previous-*"))
	if len(kept) != 1 {
		t.Fatalf("old binary kept as %v", kept)
	}
	if data, _ := os.ReadFile(kept[0]); string(data) != "old" {
		t.Fatalf("kept %q", data)
	}
}

func TestOnlyOneUpdateAtATime(t *testing.T) {
	home, exe, link := install(t)
	lock, err := acquireUpdateLock(layoutFromHome(home).dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.release()
	transport := hookTransport{latest: release11("new"), download: write("new")}
	code, said := runUpdate(home, exe, transport, func(string) (string, error) { return "1.1.0", nil })
	if code != 1 || !strings.Contains(said, "already running") {
		t.Fatalf("code %d, said %q", code, said)
	}
	assertOldInstall(t, exe, link)
}

func TestSmokeBinaryAcceptsOnlyItsOwnVersionLine(t *testing.T) {
	for script, want := range map[string]string{
		"echo 'synca 1.2.3'":         "1.2.3",
		"echo 'synca 1.2.3'; exit 1": "",
		"echo 'other 1.2.3'":         "",
		"echo 'synca nightly'":       "",
		"true":                       "",
	} {
		path := filepath.Join(t.TempDir(), "bin")
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		got, err := smokeBinary(path)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("%q: got %q, %v", script, got, err)
		}
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// The GitHub token goes to GitHub only, and a download never follows a
// redirect to a host that is not one of GitHub's.
func TestReleaseClientRedirectsAndToken(t *testing.T) {
	for target, allowed := range map[string]bool{
		"https://objects.githubusercontent.com/x":        true,
		"https://release-assets.githubusercontent.com/x": true,
		"https://evil.example/x":                         false,
		"http://objects.githubusercontent.com/x":         false,
		"https://github.com.evil.example/x":              false,
		"https://github.com:8443/x":                      false,
	} {
		auth := map[string]string{}
		client := newGitHubReleaseClient(app.latestURL(), "tok")
		client.http.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
			auth[r.URL.Host] = r.Header.Get("Authorization")
			res := &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("bytes")), Request: r}
			if r.URL.Host == "github.com" && r.URL.Path == "/a" {
				res.StatusCode = 302
				res.Header.Set("Location", target)
			}
			return res, nil
		})
		dest := filepath.Join(t.TempDir(), "asset")
		err := client.Download(context.Background(), "https://github.com/a", dest, 5)
		if (err == nil) != allowed {
			t.Errorf("%s: err %v", target, err)
		}
		if !allowed {
			if _, err := os.Stat(dest); err == nil {
				t.Errorf("%s: a file was written", target)
			}
		}
		for host, value := range auth {
			if host != "github.com" && value != "" {
				t.Errorf("%s: the token was sent to %s", target, host)
			}
		}
		if auth["github.com"] != "Bearer tok" {
			t.Errorf("%s: github.com got %q", target, auth["github.com"])
		}
	}
	for _, raw := range []string{"https://evil.example/", "http://github.com/", "https://objects.githubusercontent.com/"} {
		if got := bearerFor(raw, "tok"); got != "" {
			t.Errorf("bearerFor(%s) = %q", raw, got)
		}
	}
}

// The number of a deleted file goes to the next new one on Linux, so a
// replaced command can have the inode this update saw.
func TestAReplacedFileWithTheSameInodeIsNoticed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "synca")
	if err := os.WriteFile(path, []byte("ours"), 0o755); err != nil {
		t.Fatal(err)
	}
	before, err := fileID(path)
	if err != nil {
		t.Fatal(err)
	}
	// Written in place: same inode, other content.
	if err := os.WriteFile(path, []byte("theirs"), 0o755); err != nil {
		t.Fatal(err)
	}
	after, err := fileID(path)
	if err != nil {
		t.Fatal(err)
	}
	if after.ino != before.ino {
		t.Skip("the file system gave a new inode")
	}
	if ensureLinkUnchanged(path, before) == nil {
		t.Fatal("the replaced file passed as unchanged")
	}
}
