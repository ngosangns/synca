package cli

import (
	"fmt"
	"slices"
	"strings"
)

// checkArgs rejects, before any command runs, everything a command would
// otherwise skip over: an unknown or single-dash flag, a flag without its value,
// a repeated flag and an argument too many. A mistyped "-agents claude" used to
// be read as two ignored arguments, so the command applied to every agent.
//
// The flags a command takes come from the schema catalog (commandSpecs).

// switchFlags take no value; --name=true|false is accepted.
var switchFlags = map[string]bool{
	"json": true, "dry-run": true, "purge": true, "yes": true, "check": true, "force": true,
	"reveal": true, "strict": true, "no-hooks": true, "keep-hub": true, "contents": true,
	"no-registry": true, "update": true, "all-mcp": true,
}

// repeatableFlags may be given more than once.
var repeatableFlags = map[string]bool{"env": true, "header": true, "arg": true, "unset-env": true, "unset-header": true}

// maxArgs is how many plain arguments a command takes; -1 is any number.
var maxArgs = map[string]int{
	"skills install": 1, "skills remove": 1, "skills search": -1, "skills info": 1,
	"skills audit": 1, "skills use": 1, "skills discover": 1, "skills update": -1, "skills init": 1,
	"mcp add": 1, "mcp remove": 1, "mcp update": -1, "mcp probe": -1, "mcp search": -1,
	"mcp info": 1, "mcp install": 1, "mcp import": 1,
	"hooks add": 1, "hooks remove": 1, "hooks trust": 1, "hooks untrust": 1,
	"provider clear": 1,
	"reflect add":    1, "reflect sync": 1, "reflect remove": 1, "reflect list": 0,
}

// commandArgs finds the command in args, its flags and the arguments left over.
// ok is false for a command synca does not have; the dispatcher reports that.
func commandArgs(args []string) (path string, flags []string, rest []string, ok bool) {
	switch args[0] {
	case "help", "--help", "-h", "--version", "-V":
		return args[0], []string{"--json"}, args[1:], true
	}
	specs := commandSpecs()
	for words := 2; words >= 1; words-- {
		if len(args) < words {
			continue
		}
		path = strings.Join(args[:words], " ")
		if path == "hooks trust" {
			return path, []string{"--scope", "--cwd"}, args[words:], true
		}
		spec, found := findSpec(specs, path)
		if !found {
			continue
		}
		flags = spec.flags
		if args[0] == "hooks" {
			// Accepted so that project scope gets its own message.
			flags = append(append([]string{}, flags...), "--scope", "--cwd")
		}
		if args[0] == "sync" {
			// One list for every target: runSync says which flag does not
			// fit which target.
			flags = []string{"--scope", "--cwd", "--agents", "--dry-run", "--on-conflict", "--key", "--yes", "--strict", "--no-hooks", "--update", "--no-registry", "--json"}
		}
		return path, flags, args[words:], true
	}
	return "", nil, nil, false
}

// checkArgs returns the first problem with the arguments of a known command.
func checkArgs(args []string) error {
	path, allowed, rest, ok := commandArgs(args)
	// version and schema already refuse what they do not know.
	if !ok || path == "version" || path == "schema" {
		return nil
	}
	seen := map[string]string{}
	positional := 0
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if !strings.HasPrefix(a, "-") || a == "-" {
			positional++
			if limit := maxArgs[path]; limit >= 0 && positional > limit {
				return fmt.Errorf("unexpected argument %s for %s", quoteArg(a), path)
			}
			continue
		}
		if !strings.HasPrefix(a, "--") || a == "--" {
			return fmt.Errorf("unknown flag %s (flags start with --)", quoteArg(a))
		}
		name, val, hasValue := strings.Cut(a[2:], "=")
		if !slices.Contains(allowed, "--"+name) {
			return fmt.Errorf("unknown flag %s", quoteArg("--"+name))
		}
		next := ""
		takeNext := !hasValue && i+1 < len(rest)
		if takeNext {
			next = rest[i+1]
		}
		switch {
		case switchFlags[name]:
			if hasValue && !isBoolWord(val) {
				return fmt.Errorf("invalid --%s %s (use true|false)", name, quoteArg(val))
			}
		case name == "enabled": // the value is optional
			if takeNext && !strings.HasPrefix(next, "--") {
				val, hasValue = next, true
				i++
			}
			if hasValue && !isBoolWord(val) {
				return fmt.Errorf("invalid --enabled %s (use true|false)", quoteArg(val))
			}
		default:
			if !hasValue {
				if !takeNext || (strings.HasPrefix(next, "-") && next != "-") {
					return fmt.Errorf("--%s needs a value (write --%s=VALUE when it starts with -)", name, name)
				}
				val = next
				i++
			}
			// An empty --agents has its own message, from ParseAgentList.
			if val == "" && name != "agents" && name != "description" {
				return fmt.Errorf("--%s needs a value", name)
			}
		}
		if before, again := seen[name]; again && !repeatableFlags[name] && (!switchFlags[name] || before != val) {
			return fmt.Errorf("--%s is given more than once", name)
		}
		seen[name] = val
	}
	return nil
}

func isBoolWord(s string) bool {
	switch strings.ToLower(s) {
	case "true", "1", "yes", "false", "0", "no":
		return true
	}
	return false
}
