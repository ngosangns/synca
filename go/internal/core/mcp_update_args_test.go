package core

import (
	"reflect"
	"testing"

	"github.com/ngosangns/synca/go/internal/mcpregistry"
)

// `mcp update` rebuilt the command from the registry with no argument values:
// a required one made the server impossible to update, and optional ones went
// back to their defaults.
func TestInstalledArgsRoundTrip(t *testing.T) {
	pkg := npmPackage()
	pkg.RuntimeArguments = []mcpregistry.Argument{{Type: "named", Name: "--memory"}}
	pkg.PackageArguments = []mcpregistry.Argument{
		{Type: "positional", ValueHint: "root", IsRequired: true},
		{Type: "named", Name: "--port", Default: "80"},
		{Type: "named", Name: "--level", Default: "info"},
		{Type: "named", Name: "--fixed", Value: "yes"},
		{Type: "positional", ValueHint: "extra"},
		{Type: "positional", ValueHint: "mode", Default: "fast"},
	}
	for _, args := range []map[string]string{
		{"root": "/tmp"},
		{"root": "/tmp", "port": "8080", "memory": "1g"},
		{"root": "/a b", "extra": "more", "mode": "slow"},
	} {
		server := registryServer([]mcpregistry.Package{pkg}, nil)
		_, norm, _ := mustRegistry(t, server, McpRegistryOptions{Args: args})
		got := installedArgs(server, "npm", norm)
		if !reflect.DeepEqual(got, args) {
			t.Errorf("installed with %v, read back %v from %v %v", args, got, norm.Command, norm.Args)
		}
	}
}

func TestInstalledURLVariablesRoundTrip(t *testing.T) {
	server := registryServer(nil, []mcpregistry.Remote{{
		Type: "streamable-http", URL: "https://{tenant}.example.test/{region}/mcp",
		Variables: map[string]mcpregistry.Input{"tenant": {IsRequired: true}, "region": {Default: "eu"}},
	}})
	args := map[string]string{"tenant": "acme"}
	_, norm, _ := mustRegistry(t, server, McpRegistryOptions{Args: args})
	if got := installedArgs(server, "streamable-http", norm); !reflect.DeepEqual(got, args) {
		t.Errorf("read back %v from %s", got, *norm.URL)
	}
}
