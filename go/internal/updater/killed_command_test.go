package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"testing"
)

type killedHere struct{}

// runUpdate installs latest over current, killed before its nth change of the
// install when at > 0. It reports whether it got that far.
func updateKilledAt(t *testing.T, home, current, latest string, args []string, at int) (killed bool) {
	t.Helper()
	payload := []byte("#!/bin/sh\necho " + latest + "\n")
	sum := sha256.Sum256(payload)
	body := releaseJSON("v"+latest, "synca-v"+latest+"-darwin-arm64", uint64(len(payload)), "sha256:"+hex.EncodeToString(sum[:]), false, false)
	seen := 0
	step = func() {
		if seen++; seen == at {
			panic(killedHere{})
		}
	}
	defer func() {
		step = func() {}
		if r := recover(); r != nil {
			if _, ok := r.(killedHere); !ok {
				panic(r)
			}
			killed = true
		}
	}()
	_ = Run(context.Background(), Options{
		Args:              args,
		Version:           current,
		Home:              home,
		CurrentExe:        filepath.Join(home, ".local", "share", "synca", "bin", "synca-"+current),
		PlatformSupported: boolPtr(true),
		Transport:         staticTransport{latest: body, payload: payload},
		Smoke:             func(string) (string, error) { return latest, nil },
		Stdout:            io.Discard,
		Stderr:            io.Discard,
	})
	return false
}

func installedCommand(t *testing.T, version string) string {
	t.Helper()
	home := t.TempDir()
	l := layoutFromHome(home)
	for _, d := range []string{l.dir, filepath.Dir(l.link)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(l.versioned(version), []byte("#!/bin/sh\necho "+version+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../share/synca/bin/synca-"+version, l.link); err != nil {
		t.Fatal(err)
	}
	return home
}

// Wherever an update is killed, `synca` still starts, as the old or the new
// version.
func TestKilledUpdateLeavesACommandThatRuns(t *testing.T) {
	for name, tc := range map[string]struct {
		latest string
		args   []string
	}{
		"update":    {"1.1.0", nil},
		"reinstall": {"1.0.0", []string{"--force"}},
	} {
		t.Run(name, func(t *testing.T) {
			for at := 1; ; at++ {
				home := installedCommand(t, "1.0.0")
				killed := updateKilledAt(t, home, "1.0.0", tc.latest, tc.args, at)
				got, err := os.ReadFile(layoutFromHome(home).link)
				if err != nil {
					t.Fatalf("killed before change %d: the command is gone: %v", at, err)
				}
				if old, new := "#!/bin/sh\necho 1.0.0\n", "#!/bin/sh\necho "+tc.latest+"\n"; string(got) != old && string(got) != new {
					t.Fatalf("killed before change %d: the command is %q", at, got)
				}
				if !killed {
					if at < 3 {
						t.Fatalf("only %d changes were made", at-1)
					}
					return
				}
			}
		})
	}
}

// What `update` does for every relation between the two versions and every
// flag: it installs only a newer release, or the same one with --force, and
// never with --check.
func TestUpdateDecisionTable(t *testing.T) {
	for _, latest := range []string{"0.9.0", "1.0.0", "1.1.0"} {
		for _, check := range []bool{false, true} {
			for _, force := range []bool{false, true} {
				var args []string
				if check {
					args = append(args, "--check")
				}
				if force {
					args = append(args, "--force")
				}
				home := installedCommand(t, "1.0.0")
				l := layoutFromHome(home)
				before, err := os.Stat(l.link)
				if err != nil {
					t.Fatal(err)
				}
				updateKilledAt(t, home, "1.0.0", latest, args, 0)
				after, err := os.Stat(l.link)
				if err != nil {
					t.Fatalf("latest %s %v: %v", latest, args, err)
				}
				want := !check && (latest == "1.1.0" || latest == "1.0.0" && force)
				if got := !os.SameFile(before, after); got != want {
					t.Errorf("latest %s with %v: installed = %t, want %t", latest, args, got, want)
				}
			}
		}
	}
}
