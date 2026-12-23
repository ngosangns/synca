package cli

import (
	"slices"
	"strings"
	"testing"
)

// The catalog is what agents read, so it must name exactly the flags the CLI
// takes. --help is left out everywhere, and hooks accept --scope/--cwd only to
// reject project scope.
func TestSchemaCatalogMatchesAcceptedFlags(t *testing.T) {
	specs := commandSpecs()
	for _, path := range []string{
		"mcp list", "mcp add", "mcp remove", "mcp update", "mcp probe", "mcp search",
		"mcp browse", "mcp info", "mcp install", "mcp export", "mcp import",
		"hooks list", "hooks add", "hooks remove", "hooks untrust", "hooks sync",
	} {
		spec, ok := findSpec(specs, path)
		if !ok {
			t.Errorf("%s is missing from the catalog", path)
			continue
		}
		group, sub, _ := strings.Cut(path, " ")
		allowed := mcpAllow(sub)
		if group == "hooks" {
			allowed = hooksAllow(sub)
			delete(allowed, "scope")
			delete(allowed, "cwd")
		}
		delete(allowed, "help")
		var want, got []string
		for name := range allowed {
			want = append(want, "--"+name)
		}
		got = append(got, spec.flags...)
		slices.Sort(want)
		slices.Sort(got)
		if !slices.Equal(want, got) {
			t.Errorf("%s flags\n catalog %v\n cli     %v", path, got, want)
		}
	}
}
