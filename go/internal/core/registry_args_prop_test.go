package core

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/ngosangns/synca/go/internal/mcpregistry"
	"pgregory.net/rapid"
)

// `mcp update` reads the values a person chose back out of the installed
// config. Installing what it read must give the same command again.
func TestPropInstalledArgsRebuildTheSameCommand(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		value := rapid.SampledFrom([]string{"v", "a b", "x=y", "8080", "/tmp/d", "-1", "--port=9", "--mode", "pkg@2.0.0", "info", "fast"})
		var user = map[string]string{}
		position := 0
		// A program cannot tell which of two optional positionals it got, so
		// one is only set when the ones before it are.
		gap := false
		decls := func(where string) []mcpregistry.Argument {
			var out []mcpregistry.Argument
			for i := 0; i < rapid.IntRange(0, 3).Draw(t, where); i++ {
				label := fmt.Sprintf("%s%d", where, i)
				d := mcpregistry.Argument{
					Type:       rapid.SampledFrom([]string{"named", "positional"}).Draw(t, label+"type"),
					IsRequired: rapid.Bool().Draw(t, label+"required"),
				}
				switch rapid.SampledFrom([]string{"plain", "plain", "default", "fixed"}).Draw(t, label+"kind") {
				case "default":
					d.Default = rapid.SampledFrom([]string{"info", "fast"}).Draw(t, label+"default")
				case "fixed":
					d.Value = "fixed-" + label
				}
				key := label
				if d.Type == "named" {
					d.Name = "--" + label
				} else {
					position++
					d.ValueHint = label
				}
				optional := d.Type == "positional" && !d.IsRequired && d.Default == "" && d.Value == ""
				must := d.IsRequired && d.Default == ""
				if d.Value == "" && !(optional && gap) && (must || rapid.Bool().Draw(t, label+"set")) {
					user[key] = value.Draw(t, label+"value")
				} else if optional {
					gap = true
				}
				out = append(out, d)
			}
			return out
		}
		typ := rapid.SampledFrom([]string{"npm", "pypi", "oci"}).Draw(t, "type")
		pkg := mcpregistry.Package{RegistryType: typ, Identifier: "@scope/pkg", Version: "1.2.3",
			RuntimeArguments: decls("run"), PackageArguments: decls("pkg")}
		server := &mcpregistry.Server{Name: "io.test/server", Version: "1.2.3", Packages: []mcpregistry.Package{pkg}}
		_, norm, _, err := McpFromRegistry(server, McpRegistryOptions{Args: user})
		if err != nil {
			t.Skip(err)
		}
		read := installedArgs(server, typ, norm)
		_, again, _, err := McpFromRegistry(server, McpRegistryOptions{Args: read})
		if err != nil {
			t.Fatalf("installed with %v, read back %v: %v", user, read, err)
		}
		a := append(append([]string{}, norm.Command...), norm.Args...)
		b := append(append([]string{}, again.Command...), again.Args...)
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("installed with %v\n  %s\nread back %v\n  %s", user, strings.Join(a, " | "), read, strings.Join(b, " | "))
		}
	})
}
