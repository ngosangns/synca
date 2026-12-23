package core

import (
	"regexp"
	"strings"

	"github.com/ngosangns/synca/go/internal/mcpregistry"
)

// declaredArg is one registry argument with the --arg name install uses for it.
type declaredArg struct {
	key   string
	named bool
	decl  mcpregistry.Argument
}

// declaredArgs names the arguments the way resolveArguments does: positions are
// counted across runtime arguments first, then package arguments.
func declaredArgs(pkg *mcpregistry.Package) (runtime, rest []declaredArg) {
	position := 0
	name := func(decls []mcpregistry.Argument) []declaredArg {
		var out []declaredArg
		for _, d := range decls {
			if strings.EqualFold(strings.TrimSpace(d.Type), "named") {
				out = append(out, declaredArg{key: strings.TrimLeft(strings.TrimSpace(d.Name), "-"), named: true, decl: d})
				continue
			}
			position++
			key := strings.TrimSpace(d.ValueHint)
			if !registryArgKeyRe.MatchString(key) {
				key = fmtArgKey(position)
			}
			out = append(out, declaredArg{key: key, decl: d})
		}
		return out
	}
	return name(pkg.RuntimeArguments), name(pkg.PackageArguments)
}

// matchArgs reads the values the user chose out of the tokens an install wrote.
// A value the registry fixes or defaults is left out, so a new version's value
// wins. Optional positionals are skipped when there are too few tokens.
func matchArgs(decls []declaredArg, tokens []string, out map[string]string) {
	used := make([]bool, len(tokens))
	keep := func(d declaredArg, value string) {
		if d.decl.Value == "" && value != d.decl.Default {
			out[d.key] = value
		}
	}
	var positional []declaredArg
	for _, d := range decls {
		if !d.named {
			positional = append(positional, d)
			continue
		}
		flag := "--" + d.key
		for i, tok := range tokens {
			if used[i] {
				continue
			}
			if value, ok := strings.CutPrefix(tok, flag+"="); ok || tok == flag {
				used[i] = true
				keep(d, value)
				break
			}
		}
	}
	var free []string
	for i, tok := range tokens {
		if !used[i] {
			free = append(free, tok)
		}
	}
	optional := func(d declaredArg) bool { return !d.decl.IsRequired && d.decl.Value == "" && d.decl.Default == "" }
	spare := len(free)
	for _, d := range positional {
		if !optional(d) {
			spare--
		}
	}
	next := 0
	for _, d := range positional {
		if optional(d) {
			if spare <= 0 {
				continue
			}
			spare--
		}
		if next < len(free) {
			keep(d, free[next])
			next++
		}
	}
}

// installedArgs recovers the --arg values of an installed server from its
// current config, described by the registry record of the installed version.
func installedArgs(server *mcpregistry.Server, variant string, current *McpNormalized) map[string]string {
	out := map[string]string{}
	if !isPackageVariant(variant) {
		remoteType := "streamable-http"
		if variant == "sse" {
			remoteType = "sse"
		}
		if remote := firstRegistryRemote(server, remoteType); remote != nil && current.URL != nil {
			matchURLVariables(remote, *current.URL, out)
		}
		return out
	}
	pkg := firstRegistryPackage(server, variant)
	if pkg == nil {
		return out
	}
	argv := append(append([]string{}, current.Command...), current.Args...)
	identifier := strings.TrimSpace(pkg.Identifier)
	at := -1
	for i, tok := range argv {
		if rest, ok := strings.CutPrefix(tok, identifier); ok && i > 0 &&
			(strings.HasPrefix(rest, "@") || strings.HasPrefix(rest, "==") || strings.HasPrefix(rest, ":")) {
			at = i
			break
		}
	}
	if at < 0 {
		return out
	}
	before := argv[1:at]
	switch {
	case variant == "npm" && len(before) > 0 && before[0] == "-y":
		before = before[1:]
	case variant == "oci" && len(before) >= 3 && before[0] == "run":
		before = before[3:] // run -i --rm
	}
	runtime, rest := declaredArgs(pkg)
	matchArgs(runtime, before, out)
	matchArgs(rest, argv[at+1:], out)
	return out
}

var urlVariableRe = regexp.MustCompile(`\\\{([A-Za-z0-9_.-]+)\\\}`)

// matchURLVariables reads {name} values back out of an installed remote URL.
func matchURLVariables(remote *mcpregistry.Remote, installed string, out map[string]string) {
	var names []string
	pattern := urlVariableRe.ReplaceAllStringFunc(regexp.QuoteMeta(strings.TrimSpace(remote.URL)), func(m string) string {
		names = append(names, m[2:len(m)-2])
		return "(.*?)"
	})
	re, err := regexp.Compile("^" + pattern + "$")
	if err != nil {
		return
	}
	match := re.FindStringSubmatch(installed)
	if match == nil {
		return
	}
	for i, name := range names {
		spec, declared := remote.Variables[name]
		if declared && spec.Value == "" && match[i+1] != spec.Default {
			out[name] = match[i+1]
		}
	}
}

// onlyDeclared drops recovered values the new version no longer asks for, which
// install would reject as unknown.
func onlyDeclared(args map[string]string, server *mcpregistry.Server) map[string]string {
	declared := map[string]bool{}
	for i := range server.Packages {
		runtime, rest := declaredArgs(&server.Packages[i])
		for _, d := range append(runtime, rest...) {
			declared[d.key] = true
		}
	}
	for _, remote := range server.Remotes {
		for name := range remote.Variables {
			declared[name] = true
		}
	}
	out := map[string]string{}
	for k, v := range args {
		if declared[k] {
			out[k] = v
		}
	}
	return out
}
