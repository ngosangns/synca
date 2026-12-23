package cli

import (
	"strings"
	"testing"
)

// Whatever stands around it, a --dry-run on the command line stays on.
func FuzzDryRunIsNeverSwallowed(f *testing.F) {
	f.Add("--enabled", "--agents", "claude")
	f.Add("--enabled=", "x", "--env=")
	f.Add("--command", "--", "-x")
	f.Fuzz(func(t *testing.T, a, b, c string) {
		for _, arg := range []string{a, b, c} {
			if arg == "--dry-run" || strings.HasPrefix(arg, "--dry-run=") {
				return // an explicit later value may turn it off
			}
		}
		for _, args := range [][]string{{a, b, c, "--dry-run"}, {a, "--dry-run", b, c}} {
			for _, bools := range []map[string]bool{commonBool, mcpBoolFlags(), hooksBool} {
				if !parseFlags(args, bools).bools["dry-run"] {
					t.Fatalf("--dry-run lost in %q", args)
				}
			}
		}
	})
}
