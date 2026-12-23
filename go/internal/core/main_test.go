package core

import (
	"os"
	"testing"
)

// TestMain points HOME at a throwaway directory before any test runs, so a test
// that forgets to set its own HOME still cannot reach the developer's files.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "synca-test-home-*")
	if err != nil {
		panic(err)
	}
	os.Setenv("HOME", home)
	for _, k := range []string{"XDG_STATE_HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME"} {
		os.Unsetenv(k)
	}
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}
