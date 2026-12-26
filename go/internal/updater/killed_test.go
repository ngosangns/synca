package updater

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func updateWindow(t *testing.T, home string) (code int, said string) {
	t.Helper()
	sum := sha256.Sum256([]byte("zip"))
	latest := "2.0.0"
	var out bytes.Buffer
	code = finishWindow(context.Background(), updateEnv{home: home}, updateFlags{}, windowFake{"zip"},
		windowDocument(hex.EncodeToString(sum[:])), report{latest: &latest}, "done", &out, &out)
	return code, out.String()
}

func fakeWindowTools(t *testing.T) {
	t.Helper()
	running, unpack, verify, swap, moved := windowRunning, windowUnpack, windowVerify, windowSwap, windowMoved
	t.Cleanup(func() {
		windowRunning, windowUnpack, windowVerify, windowSwap, windowMoved = running, unpack, verify, swap, moved
	})
	windowRunning = func(string) bool { return false }
	windowVerify = func(string) error { return nil }
	windowUnpack = func(_, dir string) error {
		writeWindow(t, filepath.Join(dir, windowDisplay+".app"), windowBundleID, "2.0.0")
		return nil
	}
}

// killed runs f and reports whether it stopped at a kill point. Deferred
// clean-up is what a killed process does not do, so the test saves the folder.
func killed(f func()) (stopped bool) {
	defer func() { stopped = recover() != nil }()
	f()
	return false
}

func TestTheAppIsSwappedInOneStep(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the swap is macOS only")
	}
	fakeWindowTools(t)
	home := t.TempDir()
	bundle := windowPath(home)
	writeWindow(t, bundle, windowBundleID, "1.0.0")
	windowMoved = func() { t.Error("the app was away between two renames") }
	if code, said := updateWindow(t, home); code != 0 {
		t.Fatal(said)
	}
	if got, _ := installedWindow(bundle); got != "2.0.0" {
		t.Fatalf("installed %q", got)
	}
	if left, _ := filepath.Glob(filepath.Join(home, "Applications", ".*")); len(left) != 0 {
		t.Fatalf("left behind %v", left)
	}
}

// Where the volume cannot swap, and in every version up to 0.9.1, a run killed
// between the renames leaves the app in the stage folder. The next one puts it
// back and updates it.
func TestAnAppLeftAsideByAKilledUpdateComesBack(t *testing.T) {
	fakeWindowTools(t)
	windowSwap = func(_, _ string) error { return errors.ErrUnsupported }
	home := t.TempDir()
	bundle := windowPath(home)
	writeWindow(t, bundle, windowBundleID, "1.0.0")
	kept := filepath.Join(t.TempDir(), "kept")
	windowMoved = func() {
		stages, _ := filepath.Glob(filepath.Join(home, "Applications", ".synca-update-*"))
		if err := os.Rename(stages[0], kept); err != nil {
			t.Fatal(err)
		}
		panic("killed")
	}
	if !killed(func() { updateWindow(t, home) }) {
		t.Fatal("the run was not stopped")
	}
	if err := os.Rename(kept, filepath.Join(home, "Applications", ".synca-update-1")); err != nil {
		t.Fatal(err)
	}
	if _, ok := installedWindow(bundle); ok {
		t.Fatal("the app is there: the kill point is wrong")
	}
	windowMoved = func() {}
	if code, said := updateWindow(t, home); code != 0 {
		t.Fatal(said)
	}
	if got, _ := installedWindow(bundle); got != "2.0.0" {
		t.Fatalf("installed %q", got)
	}
	if left, _ := filepath.Glob(filepath.Join(home, "Applications", ".*")); len(left) != 0 {
		t.Fatalf("left behind %v", left)
	}
}

// When the old app cannot go back either, the message says where it is, so it
// must still be there.
func TestAnAppThatCannotGoBackIsNotDeleted(t *testing.T) {
	fakeWindowTools(t)
	windowSwap = func(_, _ string) error { return errors.ErrUnsupported }
	home := t.TempDir()
	bundle := windowPath(home)
	writeWindow(t, bundle, windowBundleID, "1.0.0")
	windowMoved = func() { // something else takes the place
		if err := os.MkdirAll(filepath.Join(bundle, "x"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	code, said := updateWindow(t, home)
	if code == 0 || !strings.Contains(said, "the old app is in ") {
		t.Fatalf("code %d, said %q", code, said)
	}
	old, _ := filepath.Glob(filepath.Join(home, "Applications", ".synca-update-*", windowAside))
	if len(old) != 1 {
		t.Fatal("the old app is gone")
	}
}

type endless struct{ read int64 }

func (e *endless) Read(p []byte) (int, error) { e.read += int64(len(p)); return len(p), nil }

func TestADownloadStopsAtTheListedSize(t *testing.T) {
	body := &endless{}
	client := newGitHubReleaseClient(app.latestURL(), "")
	client.http.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(io.LimitReader(body, 64<<20)), Request: r}, nil
	})
	dest := filepath.Join(t.TempDir(), "asset")
	err := client.Download(context.Background(), "https://github.com/a", dest, 1000)
	if err == nil || !strings.Contains(err.Error(), "larger") {
		t.Errorf("error is %v", err)
	}
	if st, err := os.Stat(dest); err == nil && st.Size() > 1001 {
		t.Errorf("wrote %d bytes for an asset of 1000", st.Size())
	}
}
