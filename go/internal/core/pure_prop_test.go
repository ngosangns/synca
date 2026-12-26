package core

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ngosangns/synca/go/internal/mcpregistry"
	"pgregory.net/rapid"
)

// A shell-quoted argument list comes back as it was written.
func TestPropCommandLineSplit(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		want := rapid.SliceOfN(rapid.StringMatching(`[a-z =\-\t$\\]{0,8}|[a-z"]{1,6}|[a-z']{1,6}`), 1, 5).Draw(t, "args")
		var line []string
		for _, arg := range want {
			quote := `"`
			if strings.Contains(arg, `"`) {
				quote = `'`
			}
			if arg != "" && !strings.ContainsAny(arg, " \t\"'") && rapid.Bool().Draw(t, "bare") {
				quote = ""
			}
			line = append(line, quote+arg+quote)
		}
		if got := ParseCommandLine(strings.Join(line, " ")); !reflect.DeepEqual(got, want) {
			t.Fatalf("%q split as %q, want %q", strings.Join(line, " "), got, want)
		}
	})
}

// Whatever a skill calls itself, its key stays one folder name, and naming it
// again changes nothing.
func TestPropSkillKeys(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		name := rapid.String().Draw(t, "name")
		key, slug := NormalizeKey(name), SkillSlug(name)
		if NormalizeKey(key) != key || SkillSlug(slug) != slug {
			t.Fatalf("%q: key %q -> %q, slug %q -> %q", name, key, NormalizeKey(key), slug, SkillSlug(slug))
		}
		if slug != "" && !safeName(slug) {
			t.Fatalf("%q: slug %q leaves its folder", name, slug)
		}
		if safeName(key) && filepath.Dir(filepath.Join("/root/skills", key)) != "/root/skills" {
			t.Fatalf("%q: key %q leaves its folder", name, key)
		}
	})
}

// A login in any http Git URL is dropped, and nothing but the login changes.
func TestPropWithoutLogin(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		scheme := rapid.SampledFrom([]string{"http", "https"}).Draw(t, "scheme")
		user := rapid.StringMatching(`[A-Za-z0-9_]{1,12}`).Draw(t, "user")
		pass := rapid.StringMatching(`[A-Za-z0-9_]{0,12}`).Draw(t, "pass")
		rest := rapid.StringMatching(`[a-z]{1,8}(\.[a-z]{2,3})?(:[1-9][0-9]{1,3})?(/[a-z0-9._-]{1,8}){0,3}`).Draw(t, "rest")
		login := user
		if pass != "" {
			login += ":" + pass
		}
		if got := withoutLogin(scheme + "://" + login + "@" + rest); got != scheme+"://"+rest {
			t.Fatalf("got %q", got)
		}
		if got := withoutLogin(scheme + "://" + rest); got != scheme+"://"+rest {
			t.Fatalf("changed a URL without a login: %q", got)
		}
	})
}

// URL variables a person chose are read back from the installed URL.
func TestPropURLVariablesRoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		value := rapid.StringMatching(`[a-z0-9-]{1,8}`)
		args := map[string]string{"tenant": value.Draw(t, "tenant")}
		if rapid.Bool().Draw(t, "setRegion") {
			args["region"] = value.Filter(func(s string) bool { return s != "eu" }).Draw(t, "region")
		}
		server := registryServer(nil, remoteWithVariables())
		_, norm, _, err := McpFromRegistry(server, McpRegistryOptions{Args: args})
		if err != nil {
			t.Fatal(err)
		}
		if got := installedArgs(server, "streamable-http", norm); !reflect.DeepEqual(got, args) {
			t.Fatalf("installed with %v, read back %v from %s", args, got, *norm.URL)
		}
	})
}

func remoteWithVariables() []mcpregistry.Remote {
	return []mcpregistry.Remote{{
		Type: "streamable-http", URL: "https://{tenant}.example.test/{region}/mcp",
		Variables: map[string]mcpregistry.Input{"tenant": {IsRequired: true}, "region": {Default: "eu"}},
	}}
}
