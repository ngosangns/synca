package core

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

// A credential belongs to one server: env and header values of an entry are
// carried over to a new definition only when it is still that server.

// sameMcpServer compares two definitions: endpoints by scheme, host and port,
// commands by the package or program they run, whatever its version or flags.
// An entry that names neither is taken to be the same.
func sameMcpServer(next, old *McpNormalized) bool {
	a, b := serverIdentity(next), serverIdentity(old)
	if a == "" || b == "" || a == b {
		return true
	}
	// A command line that cannot be read is the same only when nothing changed.
	return slices.Equal(commandLine(next), commandLine(old)) && len(commandLine(next)) > 0 && next.URL == nil && old.URL == nil
}

func commandLine(n *McpNormalized) []string {
	return append(append([]string{}, n.Command...), n.Args...)
}

func serverIdentity(n *McpNormalized) string {
	if n.URL != nil && strings.TrimSpace(*n.URL) != "" {
		return urlIdentity(strings.TrimSpace(*n.URL))
	}
	argv := commandLine(n)
	if len(argv) == 0 {
		return ""
	}
	return programIdentity(argv)
}

func urlIdentity(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "url " + raw
	}
	scheme, port := strings.ToLower(u.Scheme), u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[scheme]
	}
	return "url " + scheme + "://" + strings.ToLower(u.Hostname()) + ":" + port
}

// runnerFlags says which flags of a launcher take a value, so that the first
// other word is what it runs. A flag it does not list makes the line unreadable.
type runnerFlags struct {
	value    []string // takes the next word; does not change what runs
	boolean  []string
	identity []string // takes a value that does change what runs
	packages []string // names the package to run
}

var (
	npmFlags = runnerFlags{
		value:    []string{"--cache", "--userconfig", "--node-options", "--loglevel"},
		boolean:  []string{"-y", "--yes", "-q", "--quiet", "--no", "--no-install", "--prefer-online", "--prefer-offline", "--offline", "--silent", "--ignore-existing", "--bun"},
		identity: []string{"--registry"},
		packages: []string{"-p", "--package"},
	}
	uvFlags = runnerFlags{
		value:    []string{"--with", "--with-editable", "--with-requirements", "-p", "--python", "--env-file", "--prerelease", "--python-preference", "--cache-dir", "--link-mode"},
		boolean:  []string{"--no-cache", "--isolated", "--refresh", "-q", "--quiet", "-v", "--verbose", "--native-tls", "--offline", "--no-progress", "--frozen", "--locked", "--no-sync", "--no-dev", "--no-project"},
		identity: []string{"-i", "--index-url", "--extra-index-url", "--index", "--default-index", "-f", "--find-links", "--directory", "--project"},
		packages: []string{"--from", "--spec"},
	}
	containerFlags = runnerFlags{
		value: []string{"-e", "--env", "-v", "--volume", "--mount", "-p", "--publish", "--name", "--network", "--net", "-w", "--workdir", "-u", "--user", "--env-file", "-l", "--label",
			"--platform", "-m", "--memory", "--cpus", "--add-host", "-h", "--hostname", "--restart", "--pull", "--cap-add", "--cap-drop", "--security-opt", "--tmpfs", "--device", "--dns", "--ulimit", "--shm-size"},
		boolean:  []string{"-i", "-t", "-it", "-ti", "-d", "--rm", "--init", "--interactive", "--tty", "--detach", "--read-only", "--privileged", "-q", "--quiet"},
		identity: []string{"--entrypoint"},
	}
	scriptFlags = runnerFlags{
		value:   []string{"-r", "--require", "--import", "--loader", "--experimental-loader", "--env-file", "-C", "--conditions", "--title", "-W", "-X"},
		boolean: []string{"-u", "-B", "-I", "-O", "-E", "-s", "-S", "-P", "-q", "-v", "-l", "-e", "-x", "-A", "--no-warnings", "--enable-source-maps", "--no-deprecation", "--preserve-symlinks"},
	}
)

// programIdentity names what argv runs: the package a launcher fetches, the
// script an interpreter reads, or else the program itself.
func programIdentity(argv []string) string {
	program := strings.ToLower(filepath.Base(argv[0]))
	program = strings.TrimSuffix(strings.TrimSuffix(program, ".exe"), ".cmd")
	rest := argv[1:]
	whole := "argv " + strings.Join(argv, "\x00")
	sub := func(words ...string) bool {
		if len(rest) < len(words) || !slices.Equal(rest[:len(words)], words) {
			return false
		}
		rest = rest[len(words):]
		return true
	}
	run := func(kind string, flags runnerFlags, name func(string) string) string {
		var extra, packages []string
		for i := 0; i < len(rest); i++ {
			word := rest[i]
			if word == "--" {
				continue
			}
			if !strings.HasPrefix(word, "-") {
				if len(packages) == 0 {
					packages = []string{name(word)}
				}
				sort.Strings(extra)
				return strings.Join(append(append([]string{kind}, packages...), extra...), "\x00")
			}
			flag, value, joined := strings.Cut(word, "=")
			takes := slices.Contains(flags.identity, flag) || slices.Contains(flags.packages, flag) || slices.Contains(flags.value, flag)
			if takes && !joined {
				if i+1 >= len(rest) {
					return whole
				}
				i++
				value = rest[i]
			}
			switch {
			case slices.Contains(flags.identity, flag):
				extra = append(extra, flag+"="+value)
			case slices.Contains(flags.packages, flag):
				packages = append(packages, name(value))
			case takes, joined, slices.Contains(flags.boolean, flag):
			default:
				return whole
			}
		}
		return whole
	}
	switch program {
	case "cmd":
		if len(rest) > 1 && strings.EqualFold(rest[0], "/c") {
			return programIdentity(rest[1:])
		}
		return whole
	case "npx", "bunx", "pnpx":
		return run("npm", npmFlags, npmName)
	case "npm":
		if sub("exec") || sub("x") {
			return run("npm", npmFlags, npmName)
		}
	case "pnpm", "yarn":
		if sub("dlx") {
			return run("npm", npmFlags, npmName)
		}
	case "uvx":
		return run("pypi", uvFlags, pypiName)
	case "pipx":
		if sub("run") {
			return run("pypi", uvFlags, pypiName)
		}
	case "uv":
		if sub("tool", "run") {
			return run("pypi", uvFlags, pypiName)
		}
		// Flags may come before the subcommand, and --directory picks the project.
		if i := slices.Index(rest, "run"); i >= 0 {
			rest = append(append([]string{}, rest[:i]...), rest[i+1:]...)
			return run("uv run", uvFlags, sameName)
		}
		return whole
	case "docker", "podman":
		sub("container")
		if sub("run") {
			return run("image", containerFlags, imageName)
		}
		return whole
	case "node", "deno", "bun", "ruby", "bash", "sh", "zsh", "python", "python3":
	default:
		if !strings.HasPrefix(program, "python3.") {
			return "program " + argv[0]
		}
	}
	// Interpreters.
	kind := program
	if strings.HasPrefix(kind, "python") {
		kind = "python"
		if len(rest) > 1 && rest[0] == "-m" {
			return "python -m\x00" + rest[1]
		}
	}
	if program == "bun" && sub("x") {
		return run("npm", npmFlags, npmName)
	}
	if program == "deno" || program == "bun" {
		sub("run")
	}
	if slices.Contains(rest, "-c") || (kind == "node" && (slices.Contains(rest, "-e") || slices.Contains(rest, "--eval") || slices.Contains(rest, "-p"))) {
		return whole
	}
	return run(kind, scriptFlags, sameName)
}

func sameName(s string) string { return s }

// npmName drops the version of "name@1.2", "@scope/name@latest" or a Git ref.
func npmName(spec string) string {
	if strings.Contains(spec, "://") {
		return repoName(spec)
	}
	if i := strings.LastIndex(spec, "@"); i > 0 {
		return spec[:i]
	}
	return spec
}

func pypiName(spec string) string {
	if strings.Contains(spec, "://") {
		return repoName(spec)
	}
	if i := strings.IndexAny(spec, "=<>!~@[; "); i > 0 {
		spec = spec[:i]
	}
	return strings.NewReplacer("_", "-", ".", "-").Replace(strings.ToLower(spec))
}

func repoName(spec string) string {
	spec, _, _ = strings.Cut(spec, "#")
	if at := strings.LastIndex(spec, "@"); at > strings.LastIndex(spec, "/") {
		spec = spec[:at]
	}
	return spec
}

// imageName drops the tag and digest of a container image.
func imageName(image string) string {
	image, _, _ = strings.Cut(image, "@")
	if colon := strings.LastIndex(image, ":"); colon > strings.LastIndex(image, "/") {
		image = image[:colon]
	}
	return image
}

// entryAt is the raw entry of server in a config file, or nil.
func entryAt(path string, agent AgentKind, server string) (map[string]any, *McpNormalized) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil
	}
	root := map[string]any{}
	member, normalize := "mcpServers", jsonToNormalized
	switch agent {
	case AgentGrok:
		if _, err := toml.Decode(string(data), &root); err != nil {
			return nil, nil
		}
		member, normalize = "mcp_servers", tomlToNormalized
	default:
		if err := json.Unmarshal(data, &root); err != nil {
			return nil, nil
		}
		if agent == AgentOpenCode {
			member = "mcp"
		}
	}
	servers, _ := root[member].(map[string]any)
	entry, ok := servers[entryName(servers, server)].(map[string]any)
	if !ok {
		return nil, nil
	}
	return entry, normalize(entry)
}

// droppedNote is the start of the plan note that names what is not carried over.
const droppedNote = "credentials not carried over"

// noteDroppedCredentials names, never with a value, the env and header entries
// the plan's writes remove because the server has become another one. again
// says how to set them, given the server and the flags.
func noteDroppedCredentials(plan *ManagePlan, payload *McpNormalized, again func(key, flags string) string) {
	env, headers := map[string]map[string]bool{}, map[string]map[string]bool{}
	var keys []string
	add := func(into map[string]map[string]bool, key, name string) {
		if env[key] == nil && headers[key] == nil {
			keys = append(keys, key)
		}
		if into[key] == nil {
			into[key] = map[string]bool{}
		}
		into[key][name] = true
	}
	for _, a := range plan.Actions {
		if a.Kind != "upsert_mcp_hub" && a.Kind != "write_mcp_agent" {
			continue
		}
		path, agent, norm := a.Path, agentByName(a.Agent), a.Mcp
		if a.Kind == "upsert_mcp_hub" {
			path, agent = a.Hub, AgentAgents
		}
		if norm == nil {
			norm = payload
		}
		if norm == nil {
			continue
		}
		entry, old := entryAt(path, agent, a.Server)
		if entry == nil || sameMcpServer(norm, old) {
			continue
		}
		for _, field := range []string{"env", "environment"} {
			values, _ := entry[field].(map[string]any)
			for name, old := range values {
				// A blank sets nothing, so a stored value it stands for is lost.
				if v, set := norm.Env[name]; !set || (v == "" && old != "") {
					add(env, a.Server, name)
				}
			}
		}
		values, _ := entry["headers"].(map[string]any)
		for name, old := range values {
			if v, set := norm.Headers[name]; !set || (v == "" && old != "") {
				add(headers, a.Server, name)
			}
		}
	}
	for _, key := range keys {
		var what, flags []string
		if names := sortedKeys(env[key]); len(names) > 0 {
			what = append(what, "env "+strings.Join(names, ", "))
			flags = append(flags, "--env NAME=VALUE")
		}
		if names := sortedKeys(headers[key]); len(names) > 0 {
			what = append(what, "header "+strings.Join(names, ", "))
			flags = append(flags, "--header NAME=VALUE")
		}
		plan.Notes = append(plan.Notes, fmt.Sprintf(
			"%s for %s: %s. It now runs another program or address. Set them again with: %s. The files as they were are kept in %s",
			droppedNote, key, strings.Join(what, "; "), again(key, strings.Join(flags, " ")), filepath.Join(HooksStateDir(), "backups")))
	}
}

func addAgain(scope Scope) func(string, string) string {
	return func(key, flags string) string {
		return fmt.Sprintf("synca mcp add %s --scope %s <the new --command or --url> %s", key, scope, flags)
	}
}
