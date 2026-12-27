package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func releaseWith(version string) string {
	payload := "new"
	return strings.ReplaceAll(release11(payload), "1.1.0", version)
}

func TestUpdateUsage(t *testing.T) {
	home, exe, link := install(t)
	offline := hookTransport{fetchErr: errors.New("must not be asked")}
	for args, want := range map[string]struct {
		code int
		says string
	}{
		"--help":                 {0, "usage: synca update [--check] [--json] [--force]"},
		"-h":                     {0, "usage:"},
		"--check --check":        {2, "duplicate flag: --check"},
		"--json --force --force": {2, "duplicate flag: --force"},
		"--beta":                 {2, "unknown flag: --beta"},
		"1.0.0":                  {2, "usage:"},
	} {
		code, said := runUpdate(home, exe, offline, nil, strings.Fields(args)...)
		if code != want.code || !strings.Contains(said, want.says) {
			t.Errorf("%s: %d %q", args, code, said)
		}
	}
	assertOldInstall(t, exe, link)
}

// --json reports one object whatever happens, and a refusal carries its reason.
func TestUpdateJSONReports(t *testing.T) {
	home, exe, link := install(t)
	for name, c := range map[string]struct {
		version, current string
		exe              string
		supported        bool
		code             int
		available        bool
		says             string
	}{
		"newer release": {"1.1.0", "1.0.0", exe, true, 0, true, ""},
		"up to date":    {"1.0.0", "1.0.0", exe, true, 0, false, ""},
		"ahead":         {"0.9.0", "1.0.0", exe, true, 0, false, ""},
		"dev build":     {"1.1.0", "dev", exe, true, 1, false, "is not X.Y.Z"},
		"other system":  {"1.1.0", "1.0.0", exe, false, 1, false, "darwin-arm64 only"},
		"inside an app": {"1.1.0", "1.0.0", "/Applications/Synca.app/Contents/MacOS/synca", true, 1, false, "Update the app"},
		"leading zero":  {"01.1.0", "1.0.0", exe, true, 1, false, "is not vX.Y.Z"},
	} {
		var out, errOut strings.Builder
		err := Run(context.Background(), Options{
			Args: []string{"--check", "--json"}, Version: c.current, Home: home, CurrentExe: c.exe,
			PlatformSupported: boolPtr(c.supported), Transport: hookTransport{latest: releaseWith(c.version)},
			Stdout: &out, Stderr: &errOut,
		})
		var got struct {
			Current   string `json:"current"`
			Available bool   `json:"updateAvailable"`
			Error     string `json:"error"`
		}
		if jsonErr := json.Unmarshal([]byte(out.String()), &got); jsonErr != nil {
			t.Fatalf("%s: %v in %q %q", name, jsonErr, out.String(), errOut.String())
		}
		if ExitCode(err) != c.code || got.Available != c.available || got.Current != c.current || !strings.Contains(got.Error, c.says) || (c.code == 0) != (got.Error == "") {
			t.Errorf("%s: exit %d %s", name, ExitCode(err), out.String())
		}
	}
	assertOldInstall(t, exe, link)
}

func TestForceReinstallsTheSameVersion(t *testing.T) {
	home, exe, link := install(t)
	transport := hookTransport{latest: releaseWith("1.0.0"), download: write("new")}
	smoke := func(string) (string, error) { return "1.0.0", nil }
	code, said := runUpdate(home, exe, transport, smoke)
	if code != 0 || !strings.Contains(said, "already up to date") {
		t.Fatalf("%d %q", code, said)
	}
	assertOldInstall(t, exe, link)

	code, said = runUpdate(home, exe, transport, smoke, "--force")
	if code != 0 || !strings.Contains(said, "reinstalled synca 1.0.0") {
		t.Fatalf("%d %q", code, said)
	}
	if got, _ := os.ReadFile(link); string(got) != "new" {
		t.Errorf("link reads %q", got)
	}
	if _, err := os.Lstat(exe + ".previous"); !os.IsNotExist(err) {
		t.Errorf("the replaced file is still kept: %v", err)
	}
}

// A failed start leaves the old install and any backup it still has together.
func TestAFailedStartKeepsThePreviousFile(t *testing.T) {
	home, exe, link := install(t)
	previous := exe + ".previous"
	if err := os.WriteFile(previous, []byte("older"), 0o755); err != nil {
		t.Fatal(err)
	}
	transport := hookTransport{latest: releaseWith("1.1.0"), download: write("new")}
	smoke := func(string) (string, error) { return "", errors.New("smoke test failed (exit 1)") }
	code, said := runUpdate(home, exe, transport, smoke)
	if code != 1 || !strings.Contains(said, "smoke test failed") {
		t.Fatalf("code %d, said %q", code, said)
	}
	if got, err := os.ReadFile(previous); err != nil || string(got) != "older" {
		t.Fatalf("previous file changed or gone: %q %v", got, err)
	}
	if got, err := os.ReadFile(link); err != nil || string(got) != "old" {
		t.Fatalf("command reads %q, %v", got, err)
	}
}

// A successful update removes the backups an earlier rotation left beside the
// command.
func TestASuccessfulUpdateRemovesLeftoverPreviousFiles(t *testing.T) {
	home, exe, _ := install(t)
	previous := exe + ".previous"
	if err := os.WriteFile(previous, []byte("older"), 0o755); err != nil {
		t.Fatal(err)
	}
	transport := hookTransport{latest: releaseWith("1.1.0"), download: write("new")}
	code, said := runUpdate(home, exe, transport, func(string) (string, error) { return "1.1.0", nil })
	if code != 0 {
		t.Fatalf("code %d, said %q", code, said)
	}
	if _, err := os.Lstat(previous); !os.IsNotExist(err) {
		t.Fatalf("previous file left behind: %v", err)
	}
	if got, _ := os.ReadFile(layoutFromHome(home).versioned("1.1.0")); string(got) != "new" {
		t.Fatalf("installed %q", got)
	}
}

// A forced reinstall that fails after the file moved puts the old file back.
func TestFailedForceReinstallRestoresTheFile(t *testing.T) {
	home, exe, link := install(t)
	transport := hookTransport{latest: releaseWith("1.0.0"), download: write("new")}
	code, said := runUpdate(home, exe, transport, func(string) (string, error) {
		// Another installer repoints the command while this one is checking.
		if err := os.Remove(link); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("../share/synca/bin/other", link); err != nil {
			t.Fatal(err)
		}
		return "1.0.0", nil
	}, "--force")
	if code != 1 {
		t.Fatalf("%d %q", code, said)
	}
	if got, _ := os.ReadFile(exe); string(got) != "old" {
		t.Errorf("the installed file is %q", got)
	}
	if target, _ := os.Readlink(link); target != "../share/synca/bin/other" {
		t.Errorf("the other installer's link was replaced: %s", target)
	}
}

// The real client against a faked network: GitHub's refusals, a dead network and
// an answer longer than listed all stop with a reason and write nothing.
func TestReleaseClientFailures(t *testing.T) {
	answer := func(status int, body string, err error) *GitHubReleaseClient {
		c := newGitHubReleaseClient(app.latestURL(), "")
		c.http.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
			if err != nil {
				return nil, err
			}
			return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
		})
		return c
	}
	for name, c := range map[string]struct {
		client *GitHubReleaseClient
		says   string
	}{
		"rate limited": {answer(403, "", nil), "HTTP 403"},
		"server error": {answer(500, "", nil), "HTTP 500"},
		"offline":      {answer(0, "", errors.New("no route to host")), "no route to host"},
		"too long":     {answer(200, "123456789", nil), "larger than the 3 bytes"},
	} {
		dest := filepath.Join(t.TempDir(), "a")
		err := c.client.Download(context.Background(), "https://github.com/a", dest, 3)
		if err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v", name, err)
		}
		if got, statErr := os.ReadFile(dest); statErr == nil && len(got) > 4 {
			t.Errorf("%s: wrote %d bytes", name, len(got))
		}
	}
	if body, err := answer(200, "doc", nil).FetchLatest(context.Background()); err != nil || body != "doc" {
		t.Errorf("%q %v", body, err)
	}
	if _, err := answer(404, "", nil).FetchLatest(context.Background()); err == nil {
		t.Error("404 accepted")
	}
	// An existing file is never written over.
	dest := filepath.Join(t.TempDir(), "a")
	if err := os.WriteFile(dest, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := answer(200, "new", nil).Download(context.Background(), "https://github.com/a", dest, 3); err == nil {
		t.Error("wrote over a file")
	}
	if got, _ := os.ReadFile(dest); string(got) != "keep" {
		t.Errorf("%q", got)
	}
}

func TestReleaseDocumentRefusals(t *testing.T) {
	good := releaseWith("1.1.0")
	asset := good[strings.Index(good, `[{`)+1 : strings.LastIndex(good, `}]`)+1]
	for want, document := range map[string]string{
		"missing assets":      strings.Replace(good, `"assets": [`, `"other": [`, 1),
		"more than one asset": strings.Replace(good, asset, asset+","+asset, 1),
		"is not uploaded":     strings.Replace(good, `"uploaded"`, `"starter"`, 1),
		"empty size":          strings.Replace(good, `"size": 3`, `"size": 0`, 1),
		"too large":           strings.Replace(good, `"size": 3`, `"size": 9999999999`, 1),
		"digest is missing":   strings.Replace(good, `"sha256:`, `null, "x": "`, 1),
		"64 hex":              strings.Replace(good, `sha256:`, `md5:`, 1),
		"download url must":   strings.Replace(good, `github.com/ngosangns`, `evil.example/ngosangns`, 1),
		"draft":               strings.Replace(good, `"draft": false`, `"draft": true`, 1),
		"prerelease":          strings.Replace(good, `"prerelease": false`, `"prerelease": true`, 1),
		"has no asset":        strings.Replace(good, `"name": "synca-v`, `"name": "other-v`, 1),
	} {
		if _, err := parseRelease(document); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
}

// Every way the app part of an update can fail leaves the installed app as it was.
func TestFailedAppUpdateKeepsTheOldApp(t *testing.T) {
	running, unpack, verify, swap := windowRunning, windowUnpack, windowVerify, windowSwap
	t.Cleanup(func() { windowRunning, windowUnpack, windowVerify, windowSwap = running, unpack, verify, swap })
	good := func(_, dir string) error {
		writeWindow(t, filepath.Join(dir, windowDisplay+".app"), windowBundleID, "2.0.0")
		return nil
	}
	sum := sha256.Sum256([]byte("zip"))
	zipDigest := hex.EncodeToString(sum[:])
	for name, c := range map[string]struct {
		download func(string) error
		unpack   func(string, string) error
		verify   error
		swap     error
		opens    bool // the app is started while the update downloads
		says     string
	}{
		"download fails": {download: func(string) error { return &FetchError{Status: 500} }, says: "HTTP 500"},
		"unpack fails":   {unpack: func(string, string) error { return errors.New("bad zip") }, says: "cannot unpack"},
		"another version": {unpack: func(_, dir string) error {
			writeWindow(t, filepath.Join(dir, windowDisplay+".app"), windowBundleID, "1.9.0")
			return nil
		}, says: "does not hold"},
		"bad signature":    {verify: errors.New("invalid"), says: "does not verify"},
		"opened meanwhile": {opens: true, says: "is running"},
		"swap refused":     {swap: os.ErrPermission, says: "cannot install"},
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			bundle := windowPath(home)
			writeWindow(t, bundle, windowBundleID, "1.0.0")
			asked := 0
			windowRunning = func(string) bool { asked++; return c.opens && asked > 1 }
			windowUnpack, windowVerify, windowSwap = good, func(string) error { return c.verify }, swap
			if c.unpack != nil {
				windowUnpack = c.unpack
			}
			if c.swap != nil {
				windowSwap = func(string, string) error { return c.swap }
			}
			download := write("zip")
			if c.download != nil {
				download = c.download
			}
			latest := "2.0.0"
			var out, errOut strings.Builder
			code := finishWindow(context.Background(), updateEnv{home: home}, updateFlags{json: true},
				hookTransport{download: download}, windowDocument(zipDigest), report{latest: &latest}, "done", &out, &errOut)
			var got struct {
				Error string `json:"error"`
				App   struct {
					Installed string `json:"installed"`
					Updated   bool   `json:"updated"`
				} `json:"app"`
			}
			if err := json.Unmarshal([]byte(out.String()), &got); err != nil {
				t.Fatal(err, out.String())
			}
			if code != 1 || !strings.Contains(got.Error, c.says) || got.App.Updated || got.App.Installed != "1.0.0" {
				t.Errorf("%d %s", code, out.String())
			}
			if version, _ := installedWindow(bundle); version != "1.0.0" {
				t.Errorf("installed %q", version)
			}
			if left, _ := filepath.Glob(filepath.Join(home, "Applications", ".*")); len(left) != 0 {
				t.Errorf("left %v", left)
			}
		})
	}
}
