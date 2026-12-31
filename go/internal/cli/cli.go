package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/ngosangns/synca/go/internal/core"
	"github.com/ngosangns/synca/go/internal/logx"
	"github.com/ngosangns/synca/go/internal/updater"
)

// flags is a minimal clap-style flag parser: --long value, --long=value, --bool.
type flags struct {
	args      []string
	vals      map[string]string
	bools     map[string]bool
	lists     map[string][]string
	pos       []string
	flagOrder []string
}

func parseFlags(args []string, boolFlags map[string]bool) *flags {
	f := &flags{
		vals:  map[string]string{},
		bools: map[string]bool{},
		lists: map[string][]string{},
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "--") || a == "--" {
			f.pos = append(f.pos, a)
			continue
		}
		name := a[2:]
		var val string
		hasValue := false
		if eq := strings.IndexByte(name, '='); eq >= 0 {
			val, hasValue = name[eq+1:], true
			name = name[:eq]
		}
		f.flagOrder = append(f.flagOrder, name)
		if boolFlags[name] {
			// A value that is not a clear "no" keeps --dry-run on: a typo must
			// never turn a preview into a change. Other flags need a clear "yes".
			switch strings.ToLower(val) {
			case "", "true", "1", "yes":
				f.bools[name] = true
			case "false", "0", "no":
				f.bools[name] = false
			default:
				f.bools[name] = name == "dry-run"
			}
			continue
		}
		// A following --flag is never this flag's value: swallowing it would
		// drop --dry-run and turn a preview into a change.
		if !hasValue && i+1 < len(args) && !strings.HasPrefix(args[i+1], "--") {
			val = args[i+1]
			i++
		}
		f.vals[name] = val
		f.lists[name] = append(f.lists[name], val)
	}
	return f
}

func (f *flags) str(name, def string) string {
	if v, ok := f.vals[name]; ok && v != "" {
		return v
	}
	return def
}

func (f *flags) strPtr(name string) *string {
	if v, ok := f.vals[name]; ok {
		return &v
	}
	return nil
}

func (f *flags) unknownFlag(allowed map[string]bool) string {
	for _, name := range f.flagOrder {
		if !allowed[name] {
			return name
		}
	}
	return ""
}

func allow(names ...string) map[string]bool {
	out := make(map[string]bool, len(names))
	for _, name := range names {
		out[name] = true
	}
	return out
}

func (f *flags) boolVal(name string) *bool {
	if v, ok := f.vals[name]; ok {
		b := v == "" || v == "true" || v == "yes" || v == "1"
		return &b
	}
	return nil
}

var commonBool = map[string]bool{"json": true, "dry-run": true, "purge": true, "yes": true, "check": true, "force": true, "help": true, "version": true, "reveal": true, "strict": true, "no-hooks": true, "keep-hub": true, "contents": true, "no-registry": true, "update": true, "all-mcp": true}

func agentsFilter(f *flags) ([]core.AgentKind, error) {
	v, ok := f.vals["agents"]
	if !ok {
		return nil, nil
	}
	return core.ParseAgentList(v)
}

// checkAgentsFlags validates every --agents before any command runs, including
// a repeated one and one given to a command that does not read it.
func checkAgentsFlags(args []string) error {
	for _, v := range parseFlags(args, commonBool).lists["agents"] {
		if _, err := core.ParseAgentList(v); err != nil {
			return err
		}
	}
	return nil
}

func cwdOf(f *flags) string {
	return f.str("cwd", ".")
}

func scopeOf(f *flags) (core.Scope, error) {
	switch f.str("scope", "user") {
	case "user":
		return core.ScopeUser, nil
	case "project":
		return core.ScopeProject, nil
	default:
		return core.ScopeUser, fmt.Errorf("invalid --scope '%s' (use user|project)", f.str("scope", "user"))
	}
}

func jsonPretty(v any) string {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return "null"
	}
	return string(b)
}

func jsonCompact(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "null"
	}
	return string(b)
}

func Run(args []string) error {
	args, err := configureLogging(args, os.Getenv, os.Stderr)
	if err != nil {
		return failUsage(jsonIn(args), err.Error(), "see: synca help")
	}
	start := time.Now()
	logx.Debug("command start", "version", core.Version, "args", logx.Redact(strings.Join(args, " ")), "cwd", workingDir())
	err = run(args)
	elapsed := time.Since(start).Round(time.Millisecond)
	if err != nil {
		logx.Debug("command failed", "elapsed", elapsed, "exit", ExitCode(err), "err", err)
	} else {
		logx.Debug("command done", "elapsed", elapsed)
	}
	logx.Close()
	return err
}

func workingDir() string {
	wd, _ := os.Getwd()
	return wd
}

func run(args []string) error {
	if len(args) == 0 {
		printHelp()
		return nil
	}
	cmd := args[0]
	rest := args[1:]

	if !hasHelp(rest) {
		if err := checkArgs(args); err != nil {
			return failUsage(jsonIn(args), err.Error(), helpHint(cmd))
		}
		if err := checkAgentsFlags(rest); err != nil {
			return failUsage(jsonIn(args), err.Error(), "see: synca help")
		}
	}

	switch cmd {
	case "help", "--help", "-h":
		printHelp()
		return nil
	case "--version", "-V":
		fmt.Println("synca", core.Version)
		return nil
	case "version":
		return runVersion(rest)
	case "schema":
		return runSchema(rest)
	case "skills":
		return runSkills(rest)
	case "mcp":
		return runMcp(rest)
	case "hooks":
		return runHooks(rest)
	case "sync":
		return runSync(rest)
	case "reflect":
		return runReflect(rest)
	case "provider":
		return runProvider(rest)
	case "providers":
		return runProviders(rest)
	case "doctor":
		return runDoctor(rest)
	case "skill":
		return runSkill(rest)
	case "update":
		err := updater.Run(context.Background(), updater.Options{
			Args:    rest,
			Version: core.Version,
			Stdout:  os.Stdout,
			Stderr:  os.Stderr,
		})
		if err == nil {
			return nil
		}
		if _, ok := err.(*updater.ExitError); ok {
			os.Exit(updater.ExitCode(err))
		}
		return err
	default:
		return failUsage(jsonIn(args), fmt.Sprintf("unknown command '%s' (see: synca help)", cmd), "see: synca help")
	}
}

func printHelp() {
	fmt.Print(`synca — Browse and sync skills, MCP servers and hooks across coding agents

USAGE:
  synca skills <list|install|remove> [flags]
  synca mcp <list|add|remove|update|probe|search|browse|info|install|export|import> [flags]
  synca hooks <list|add|remove|trust|untrust|sync> [flags]
  synca sync <skills|mcp|hooks|all> [flags]
  synca reflect <add|list|sync|remove> [flags]
  synca provider clear <name> [--scope --cwd --all-mcp --yes --dry-run]
  synca providers list [--scope --cwd --json]
  synca doctor [--scope --cwd --json]
  synca skill <install|check> [--dest DIR]
  synca update [--check] [--json] [--force]
  synca version [--json]
  synca schema [--json] [<command>]

COMMON FLAGS:
  --scope <user|project>   default: user
  --cwd <dir>              project root hint (default: .)
  --json                   machine-readable output
  --agents <a,b,c>         restrict to agents (grok, devin, kiro, opencode, claude, cursor);
                           none selects no agent, an unknown name is an error
  --dry-run                plan only
  --yes                    confirm a destructive command when stdin is not a TTY
  --on-conflict <policy>   skip|keep-source|keep-target

LOGGING (stderr only; stdout and --json are never touched):
  --verbose                info logs            (SYNCA_LOG=info)
  --debug                  debug logs           (SYNCA_DEBUG=1 or SYNCA_LOG=debug)
  --log-level <level>      off|error|warn|info|debug|trace (SYNCA_LOG)
  --log-file <path>        also append logs to a file (SYNCA_LOG_FILE)
`)
}

// helpHint names the help page that covers cmd.
func helpHint(cmd string) string {
	switch cmd {
	case "skills", "mcp", "hooks", "sync", "reflect", "provider", "providers", "doctor", "skill", "schema", "version":
		return "see: synca " + cmd + " --help"
	}
	return "see: synca help"
}

func isHelp(s string) bool {
	return s == "--help" || s == "-h"
}

func hasHelp(args []string) bool {
	for _, arg := range args {
		if isHelp(arg) {
			return true
		}
	}
	return false
}

func jsonIn(args []string) bool {
	for _, arg := range args {
		if arg == "--json" || strings.HasPrefix(arg, "--json=") {
			return true
		}
	}
	return false
}

// stdinIsTerminal reports whether stdin is a real terminal (see isTTY).
// Tests replace it so a developer terminal cannot turn a hermetic run into a prompt.
var stdinIsTerminal = func() bool { return isTTY(os.Stdin) }

func printSkillsHelp() {
	fmt.Print(`USAGE:
  synca skills list [--scope user|project] [--cwd <dir>] [--json]
  synca skills install <source> [--scope --cwd --agents --dry-run --json]
  synca skills remove <name> [--scope --cwd --agents --purge --yes --dry-run --json]
`)
	printRegistryHelp()
}

func printMcpHelp() {
	fmt.Print(`USAGE:
  synca mcp list [--scope user|project] [--cwd <dir>] [--json] [--reveal]
  synca mcp add <name> [--transport --command --url --env KEY=VAL --header NAME=VAL --unset-env KEY --unset-header NAME --enabled --scope --cwd --agents --dry-run --json]
  synca mcp remove <name> [--scope --cwd --agents --keep-hub --yes --dry-run --json]
  synca mcp update [names...] [--version V] [--arg NAME=VAL] [--scope --cwd --agents --dry-run --json]
  synca mcp probe [names...] [--scope --cwd --timeout SECONDS --json]
  synca mcp search <query> [--limit N] [--cursor C] [--json]
  synca mcp browse [--limit N] [--cursor C] [--json]
  synca mcp info <name> [--version V] [--json]
  synca mcp install <name> [--version V] [--name KEY] [--package npm|pypi|oci]
                       [--transport stdio|http|sse] [--env KEY=VAL]...
                       [--header NAME=VAL]... [--unset-env KEY]... [--unset-header NAME]...
                       [--arg NAME=VAL]... [--enabled true|false]
                       [--scope user|project] [--cwd <dir>] [--agents a,b]
                       [--dry-run] [--force] [--json]
  synca mcp export [--out FILE] [--scope user|project] [--cwd <dir>] [--json]
  synca mcp import <file|url> [--scope user|project] [--cwd <dir>]
                  [--agents a,b] [--dry-run] [--yes] [--json]

mcp update exits 5 when a server fails to update; the others are still updated.

--keep-hub removes the server from the selected agent configs and keeps it in
the hub; the next sync adds it back. It needs --agents.

search, browse, info and install read the official MCP registry
(registry.modelcontextprotocol.io). search matches names only. browse follows
registry name order, not popularity. Version defaults to latest.

install picks a variant in this order: --package npm, pypi or oci; --transport
stdio (same package order); --transport http or sse (matching remote); otherwise
npm, pypi, oci, then streamable-http, then sse. --package cannot be combined with
--transport http or sse. The installed key defaults to the last segment of the
server name; --name overrides it. An existing key needs --force on apply; a
dry-run only adds a note.

--env overrides a declared value or default; --arg overrides an argument value.
--header overrides a registry header value and satisfies a required header;
header values are stored in the hub and the agent configs. Required env vars,
variables and arguments without a value fail with exit 2 and list only names.
Optional registry headers with a value are stored; the rest are skipped with a
note.

--dry-run still fetches the registry, it just writes nothing. JSON output never
contains env, header or variable values. MCP_REGISTRY_URL changes the registry
and MCP_REGISTRY_TOKEN adds a Bearer token for a subregistry.

mcp update re-reads the registry for servers whose origin was recorded by
mcp install, keeps their env values, and rewrites changed servers. Servers
without a recorded registry source are skipped with a note.

mcp export writes the scope's hub to a catalog: a JSON file whose servers use
the same shape agent configs do, plus the recorded registry origins. Without
--out the catalog is printed on stdout. The file holds env and header values
in plain text — keep it in a private repo and out of screenshots.

mcp import reads a catalog file (or http(s) URL) and installs every server
into the hub and the selected agent configs, recording origins so mcp update
keeps working. Servers already matching the hub are skipped; a changed one is
upserted. --dry-run prints the plan first. The import is additive: servers
only in the hub are left alone.

mcp probe connects to each server (initialize, then tools/list, resources/list
and prompts/list) and estimates its context cost: every definition serialized
as JSON, bytes / 4. Names are optional; with none, every server in the scope
is probed. Streamable HTTP, legacy SSE and stdio transports are supported —
stdio commands run locally. Disabled servers are skipped. Each server gets
--timeout seconds (default 15) and four servers run at once. Results are
cached in .mcp-probe.json keyed by a config fingerprint, so 'mcp list' serves
them until the config changes. A failed server is a row in the output, not a
command failure. The cache holds measurements only — no env, header or URL
secret values.

JSON masks every env and header value as •••••• unless --reveal. A URL password
and a secret-looking arg (--token=…, an Authorization header) are masked the
same way. --reveal prints the real values. The text list is a summary and does
not print them. --env and --header may be repeated.
`)
}

func printSyncHelp() {
	fmt.Print(`USAGE:
  synca sync <skills|mcp|hooks|all> [--scope --cwd --agents --dry-run --on-conflict --key --yes --strict --no-hooks --update --no-registry --json]

--json prints one plan: dryRun, scope, onConflict, actions, conflicts.
An apply adds applied and sets dryRun to false. Without --json the text plan is unchanged.
sync all also syncs hooks (user scope) when ~/.agents/hooks.json exists, and adds a "hooks" key to the JSON.
Hooks that no person approved (synca hooks trust) are skipped and listed; exit stays 0 unless --strict (exit 7).
--no-hooks leaves hooks out of sync all.
sync skills and sync all first restore the remote skills in the lock file that are missing on disk (fetch_skill),
through skills.sh for GitHub sources and Git otherwise. --update also reinstalls remote skills whose source changed.
--no-registry skips that step and uses no network. A registry problem is printed to stderr and does not stop the sync.
keep-source and keep-target overwrite data and need --yes when stdin is not a TTY.
--on-conflict skip leaves conflicts in place and exits 0.
`)
}

func printProviderHelp() {
	fmt.Print(`USAGE:
  synca provider clear <name> [--scope --cwd --all-mcp --yes --dry-run --json]

Removes the skills and MCP servers synca put in that agent. Skills, links,
files and MCP servers synca has no record of adding are kept and listed.
--all-mcp removes every MCP server of that agent, including your own.
`)
}

func runSkills(args []string) error {
	if len(args) == 0 {
		return failUsage(jsonIn(args), "usage: synca skills <list|install|remove>", "see: synca skills --help")
	}
	if isHelp(args[0]) || (len(args) > 1 && hasHelp(args[1:])) {
		printSkillsHelp()
		return nil
	}
	sub, rest := args[0], args[1:]
	if handled, err := runRegistry(sub, rest); handled {
		return err
	}
	f := parseFlags(rest, commonBool)
	jsonOut := f.bools["json"]
	if bad := f.unknownFlag(allow("scope", "cwd", "agents", "dry-run", "purge", "yes", "json", "help")); bad != "" {
		return failUsage(jsonOut, "unknown flag "+quoteArg("--"+bad), "see: synca skills --help")
	}
	scope, err := scopeOf(f)
	if err != nil {
		return failUsage(jsonOut, err.Error(), "see: synca skills --help")
	}
	switch sub {
	case "list":
		inv := core.ScanAll(scope, cwdOf(f))
		if jsonOut {
			fmt.Println(jsonPretty(inv.Skills))
		} else {
			fmt.Printf("Skills (%s)\n", scope)
			for _, s := range inv.Skills {
				var agents []string
				for _, p := range s.Presence {
					agents = append(agents, p.Agent)
				}
				flag := ""
				if s.Mismatch {
					flag = " MISMATCH"
				}
				fmt.Printf("  %s  [%s]%s\n", s.DisplayName, strings.Join(agents, ","), flag)
			}
			fmt.Printf("%d skill(s)\n", len(inv.Skills))
		}
		return nil
	case "install":
		if len(f.pos) < 1 {
			return failUsage(jsonOut, "usage: synca skills install <source> [--scope --agents --dry-run --cwd]", "see: synca skills --help")
		}
		filter, err := agentsFilter(f)
		if err != nil {
			return asCommandErr(jsonOut, err)
		}
		plan, log, err := core.InstallSkill(scope, cwdOf(f), f.pos[0], filter, f.bools["dry-run"])
		if err != nil {
			return applyFailed(jsonOut, log, err)
		}
		return finishManage(plan, log, f.bools["dry-run"], jsonOut)
	case "remove":
		if len(f.pos) < 1 {
			return failUsage(jsonOut, "usage: synca skills remove <name> [--scope --agents --purge --yes --dry-run --cwd]", "see: synca skills --help")
		}
		name := f.pos[0]
		purge, yes, dry := f.bools["purge"], f.bools["yes"], f.bools["dry-run"]
		filter, err := agentsFilter(f)
		if err != nil {
			return asCommandErr(jsonOut, err)
		}
		plan, err := core.PlanRemoveSkill(scope, cwdOf(f), name, filter, purge)
		if err != nil {
			return asCommandErr(jsonOut, err)
		}
		if purge && !yes && !dry && len(plan.Actions) > 0 {
			if !stdinIsTerminal() {
				return failNeedsConfirm(jsonOut, "purge deletes the canonical skill "+quoteArg(name), "pass --yes")
			}
			ok, err := confirmPurge(name)
			if err != nil {
				return asCommandErr(jsonOut, err)
			}
			if !ok {
				fmt.Println("purge cancelled")
				return nil
			}
		}
		plan.DryRun = dry
		var log []string
		if !dry {
			log, err = core.ApplyManagePlan(plan, nil)
			if err != nil {
				return applyFailed(jsonOut, log, err)
			}
		}
		return finishManage(plan, log, dry, jsonOut)
	default:
		return failUsage(jsonOut, fmt.Sprintf("unknown skills command '%s'", sub), "see: synca skills --help")
	}
}

func runMcp(args []string) error {
	if len(args) == 0 {
		return failUsage(jsonIn(args), "usage: synca mcp <list|add|remove|update|probe|search|browse|info|install>", "see: synca mcp --help")
	}
	if isHelp(args[0]) || (len(args) > 1 && hasHelp(args[1:])) {
		printMcpHelp()
		return nil
	}
	sub, rest := args[0], args[1:]
	f := parseFlags(rest, mcpBoolFlags())
	jsonOut := f.bools["json"]
	switch sub {
	case "list", "add", "remove", "update", "probe", "search", "browse", "info", "install", "export", "import":
	default:
		return failUsage(jsonOut, fmt.Sprintf("unknown mcp command '%s'", sub), "see: synca mcp --help")
	}
	if bad := f.unknownFlag(mcpAllow(sub)); bad != "" {
		return failUsage(jsonOut, "unknown flag "+quoteArg("--"+bad), "see: synca mcp --help")
	}
	switch sub {
	case "search":
		return runMcpSearch(f, jsonOut)
	case "browse":
		return runMcpBrowse(f, jsonOut)
	case "info":
		return runMcpInfo(f, jsonOut)
	case "install":
		return runMcpInstall(f, jsonOut)
	case "update":
		return runMcpUpdate(f, jsonOut)
	case "probe":
		return runMcpProbe(f, jsonOut)
	}
	scope, err := scopeOf(f)
	if err != nil {
		return failUsage(jsonOut, err.Error(), "see: synca mcp --help")
	}
	switch sub {
	case "list":
		inv := core.ScanAll(scope, cwdOf(f))
		if cache, cacheErr := core.ReadMcpProbeCache(core.McpProbeCachePath(scope, cwdOf(f))); cacheErr == nil {
			core.MergeMcpProbe(inv.Mcps, cache)
		}
		entries := inv.Mcps
		if !f.bools["reveal"] {
			entries = core.MaskMcpEntries(entries)
		}
		if jsonOut {
			fmt.Println(jsonPretty(entries))
		} else {
			fmt.Printf("MCPs (%s)\n", scope)
			for _, m := range entries {
				var agents []string
				for _, p := range m.Presence {
					agents = append(agents, p.Agent)
				}
				flag := ""
				if m.Mismatch {
					flag = " MISMATCH"
				}
				fmt.Printf("  %s  [%s]%s\n", m.Key, strings.Join(agents, ","), flag)
			}
			fmt.Printf("%d mcp server(s)\n", len(entries))
		}
		return nil
	case "add":
		if len(f.pos) < 1 {
			return failUsage(jsonOut, "usage: synca mcp add <name> [--transport --command --url --env KEY=VAL --header NAME=VAL --unset-env KEY --unset-header NAME --enabled --scope --agents --dry-run --cwd]", "see: synca mcp --help")
		}
		norm, err := core.McpFromCLI(
			f.str("transport", "stdio"),
			f.strPtr("command"),
			f.strPtr("url"),
			f.boolVal("enabled"),
		)
		if err != nil {
			return asCommandErr(jsonOut, err)
		}
		env, keys, err := parseEnvPairs(f.lists["env"])
		if err != nil {
			return failUsage(jsonOut, err.Error(), "see: synca mcp --help")
		}
		headers, headerKeys, err := parseHeaderPairs(f.lists["header"])
		if err != nil {
			return failUsage(jsonOut, err.Error(), "see: synca mcp --help")
		}
		if len(headers) > 0 && norm.Transport == "stdio" {
			return failUsage(jsonOut, "--header needs an http or sse server", "see: synca mcp --help")
		}
		norm.Env = env
		norm.EnvKeys = keys
		norm.Headers = headers
		norm.HeaderKeys = headerKeys
		if err := setUnset(norm, f); err != nil {
			return failUsage(jsonOut, err.Error(), "see: synca mcp --help")
		}
		filter, err := agentsFilter(f)
		if err != nil {
			return asCommandErr(jsonOut, err)
		}
		plan, log, err := core.AddMcp(scope, cwdOf(f), f.pos[0], norm, filter, f.bools["dry-run"])
		if err != nil {
			return applyFailed(jsonOut, log, err)
		}
		return finishManage(plan, log, f.bools["dry-run"], jsonOut)
	case "remove":
		if len(f.pos) < 1 {
			return failUsage(jsonOut, "usage: synca mcp remove <name> [--scope --agents --keep-hub --yes --dry-run --cwd]", "see: synca mcp --help")
		}
		dry, keepHub := f.bools["dry-run"], f.bools["keep-hub"]
		filter, err := agentsFilter(f)
		if err != nil {
			return asCommandErr(jsonOut, err)
		}
		if keepHub && len(filter) == 0 {
			return failUsage(jsonOut, "--keep-hub requires --agents", "see: synca mcp --help")
		}
		plan, err := core.PlanRemoveMcp(scope, cwdOf(f), f.pos[0], filter, keepHub)
		if err != nil {
			return asCommandErr(jsonOut, err)
		}
		if !keepHub && !dry && !f.bools["yes"] && len(plan.Actions) > 0 && !stdinIsTerminal() {
			return failNeedsConfirm(jsonOut, "mcp remove deletes the server from the hub and from agent configs", "pass --yes")
		}
		plan.DryRun = dry
		var log []string
		if !dry {
			log, err = core.ApplyManagePlan(plan, nil)
			if err != nil {
				return applyFailed(jsonOut, log, err)
			}
		}
		return finishManage(plan, log, dry, jsonOut)
	case "export":
		return runMcpExport(scope, f, jsonOut)
	case "import":
		return runMcpImport(scope, f, jsonOut)
	default:
		return failUsage(jsonOut, fmt.Sprintf("unknown mcp command '%s'", sub), "see: synca mcp --help")
	}
}

func mcpAllow(sub string) map[string]bool {
	switch sub {
	case "list":
		return allow("scope", "cwd", "json", "reveal", "help")
	case "add":
		return allow("scope", "cwd", "agents", "transport", "command", "url", "env", "header", "unset-env", "unset-header", "enabled", "dry-run", "json", "help")
	case "remove":
		return allow("scope", "cwd", "agents", "keep-hub", "yes", "dry-run", "json", "help")
	case "update":
		return allow("scope", "cwd", "agents", "version", "arg", "dry-run", "json", "help")
	case "probe":
		return allow("scope", "cwd", "timeout", "json", "help")
	case "search", "browse":
		return allow("limit", "cursor", "json", "help")
	case "info":
		return allow("version", "json", "help")
	case "install":
		return allow("version", "name", "transport", "package", "env", "header", "unset-env", "unset-header", "arg", "enabled",
			"scope", "cwd", "agents", "dry-run", "force", "json", "help")
	case "export":
		return allow("out", "scope", "cwd", "json", "help")
	case "import":
		return allow("scope", "cwd", "agents", "dry-run", "yes", "json", "help")
	default:
		return allow("help")
	}
}

// parseEnvPairs reads repeated --env KEY=VALUE flags. Keys are sorted.
func parseEnvPairs(pairs []string) (map[string]string, []string, error) {
	return parseKeyValuePairs("env", "KEY=VALUE", pairs, func(string) bool { return true })
}

// parseHeaderPairs reads repeated --header NAME=VALUE flags. Keys are sorted.
func parseHeaderPairs(pairs []string) (map[string]string, []string, error) {
	return parseKeyValuePairs("header", "NAME=VALUE", pairs, func(name string) bool {
		return !strings.ContainsAny(name, " \t:")
	})
}

func parseKeyValuePairs(flag, placeholder string, pairs []string, valid func(string) bool) (map[string]string, []string, error) {
	values := map[string]string{}
	var keys []string
	for _, pair := range pairs {
		key, val, ok := strings.Cut(pair, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" || !valid(key) {
			return nil, nil, fmt.Errorf("invalid --%s %s (use %s)", flag, quoteArg(pair), placeholder)
		}
		if _, exists := values[key]; !exists {
			keys = append(keys, key)
		}
		values[key] = val
	}
	sort.Strings(keys)
	if keys == nil {
		keys = []string{}
	}
	return values, keys, nil
}

// setUnset reads --unset-env and --unset-header: names to remove. A name that
// is also being set is a contradiction.
func setUnset(norm *core.McpNormalized, f *flags) error {
	read := func(flag string, set map[string]string) ([]string, error) {
		var names []string
		for _, raw := range f.lists["unset-"+flag] {
			name := strings.TrimSpace(raw)
			if name == "" || strings.Contains(name, "=") {
				return nil, fmt.Errorf("--unset-%s takes a name without a value", flag)
			}
			if _, also := set[name]; also {
				return nil, fmt.Errorf("%s is given to both --%s and --unset-%s", quoteArg(name), flag, flag)
			}
			names = append(names, name)
		}
		return names, nil
	}
	var err error
	if norm.UnsetEnv, err = read("env", norm.Env); err != nil {
		return err
	}
	norm.UnsetHeaders, err = read("header", norm.Headers)
	return err
}

func runSync(args []string) error {
	if len(args) == 0 {
		return failUsage(jsonIn(args), "usage: synca sync <skills|mcp|hooks|all>", "see: synca sync --help")
	}
	if isHelp(args[0]) || (len(args) > 1 && hasHelp(args[1:])) {
		printSyncHelp()
		return nil
	}
	sub, rest := args[0], args[1:]
	f := parseFlags(rest, commonBool)
	jsonOut := f.bools["json"]
	if bad := f.unknownFlag(allow("scope", "cwd", "agents", "dry-run", "on-conflict", "key", "yes", "json", "help", "strict", "no-hooks", "no-registry", "update")); bad != "" {
		return failUsage(jsonOut, "unknown flag "+quoteArg("--"+bad), "see: synca sync --help")
	}
	if sub == "hooks" {
		if f.str("key", "") != "" {
			return failUsage(jsonOut, "sync hooks does not take --key", "see: synca sync --help")
		}
		if f.bools["no-registry"] || f.bools["update"] {
			return failUsage(jsonOut, "--no-registry and --update only apply to sync skills and sync all", "see: synca sync --help")
		}
		if f.bools["no-hooks"] {
			return failUsage(jsonOut, "--no-hooks does not apply to sync hooks", "see: synca sync --help")
		}
		if s := f.str("scope", "user"); s != "user" {
			return failUsage(jsonOut, "hooks support --scope user only in this version", "see: synca hooks --help")
		}
		return runHooksSync(f, jsonOut)
	}
	if (f.bools["strict"] || f.bools["no-hooks"]) && sub != "all" {
		return failUsage(jsonOut, "--strict and --no-hooks only apply to sync all and sync hooks", "see: synca sync --help")
	}
	if sub == "all" && f.str("key", "") != "" {
		return failUsage(jsonOut, "sync all does not take --key", "see: synca sync --help")
	}
	scope, err := scopeOf(f)
	if err != nil {
		return failUsage(jsonOut, err.Error(), "see: synca sync --help")
	}
	cwd := cwdOf(f)
	dry := f.bools["dry-run"]
	filter, err := agentsFilter(f)
	if err != nil {
		return asCommandErr(jsonOut, err)
	}
	onConflict := f.str("on-conflict", "skip")
	policy, ok := core.ParseConflictPolicy(onConflict)
	if !ok {
		return failUsage(jsonOut, fmt.Sprintf("invalid --on-conflict '%s' (use skip|keep-source|keep-target)", onConflict), "see: synca sync --help")
	}

	if (f.bools["no-registry"] || f.bools["update"]) && sub != "skills" && sub != "all" {
		return failUsage(jsonOut, "--no-registry and --update only apply to sync skills and sync all", "see: synca sync --help")
	}
	var fetched *core.RegistrySyncResult
	if (sub == "skills" || sub == "all") && !f.bools["no-registry"] {
		key := f.str("key", "")
		fetched, err = core.SyncFromRegistry(scope, cwd, filter, key, f.bools["update"], !dry)
		if err != nil {
			return asCommandErr(jsonOut, err)
		}
		for _, w := range fetched.Warnings {
			fmt.Fprintln(os.Stderr, "registry:", w)
		}
		if !dry {
			for _, line := range fetched.Log {
				fmt.Fprintln(os.Stderr, " ", line)
			}
		}
	}

	var plan *core.SyncPlan
	switch sub {
	case "skills":
		plan, err = core.PlanSyncSkills(scope, cwd, filter, f.str("key", ""))
	case "mcp":
		plan, err = core.PlanSyncMcp(scope, cwd, filter, f.str("key", ""))
	case "all":
		var sk, mc *core.SyncPlan
		sk, err = core.PlanSyncSkills(scope, cwd, filter, "")
		if err == nil {
			mc, err = core.PlanSyncMcp(scope, cwd, filter, "")
		}
		if err == nil {
			sk.DryRun = dry
			mc.DryRun = dry
			plan = core.MergePlans(sk, mc)
		}
	default:
		return failUsage(jsonOut, fmt.Sprintf("unknown sync command '%s'", sub), "see: synca sync --help")
	}
	if err != nil {
		return asCommandErr(jsonOut, err)
	}
	plan.DryRun = dry
	if fetched != nil && len(fetched.Actions) > 0 {
		plan.Actions = append(append([]core.SyncAction{}, fetched.Actions...), plan.Actions...)
	}
	if !dry && (policy == core.ConflictKeepSource || policy == core.ConflictKeepTarget) && !f.bools["yes"] && !stdinIsTerminal() {
		return failNeedsConfirm(jsonOut, "sync --on-conflict "+policy.String()+" overwrites skill or MCP data", "pass --yes")
	}
	withHooks := sub == "all" && scope == core.ScopeUser && !f.bools["no-hooks"] && core.HooksHubExists()
	hookPolicy := policy
	if hookPolicy == core.ConflictKeepTarget {
		hookPolicy = core.ConflictSkip
	}
	if jsonOut {
		if dry {
			var hd *hooksPlanDocument
			if withHooks {
				hp, _, err := syncHooksNow(filter, hookPolicy, true)
				if err != nil {
					return asCommandErr(jsonOut, err)
				}
				d := hooksPlanDoc(hp, hookPolicy.String(), true, nil)
				hd = &d
			}
			return writeSyncJSON(plan, policy.String(), true, nil, hd)
		}
		decisions := core.NewDecisions(policy)
		decisions.Agents = filter
		log, err := core.ApplyPlan(plan, cwd, scope, decisions)
		if err != nil {
			return applyFailed(jsonOut, log, err)
		}
		var hd *hooksPlanDocument
		var hp *core.HooksPlan
		if withHooks {
			var hlog []string
			hp, hlog, err = syncHooksNow(filter, hookPolicy, false)
			if err != nil {
				return asCommandErr(jsonOut, err)
			}
			d := hooksPlanDoc(hp, hookPolicy.String(), false, hlog)
			hd = &d
		}
		if err := writeSyncJSON(plan, policy.String(), false, log, hd); err != nil {
			return err
		}
		return strictHooksStatus(f, hp, true)
	}

	printPlan(plan)
	decisions, err := resolveCLIConflicts(plan, onConflict, dry)
	if err != nil {
		return asCommandErr(false, err)
	}
	decisions.Agents = filter
	if dry {
		fmt.Printf("(dry-run; no changes) on-conflict=%s\n", decisions.Default.String())
		if withHooks {
			hp, _, err := syncHooksNow(filter, hookPolicy, true)
			if err != nil {
				return asCommandErr(false, err)
			}
			fmt.Println("hooks:")
			printHooksPlan(hp, nil, true)
		}
		return nil
	}
	log, err := core.ApplyPlan(plan, cwd, scope, decisions)
	if err != nil {
		return applyFailed(false, log, err)
	}
	for _, line := range log {
		fmt.Println(" ", line)
	}
	if withHooks {
		hp, hlog, err := syncHooksNow(filter, hookPolicy, false)
		if err != nil {
			return asCommandErr(false, err)
		}
		fmt.Println("hooks:")
		printHooksPlan(hp, hlog, false)
		return strictHooksStatus(f, hp, false)
	}
	return nil
}

// strictHooksStatus turns hooks skipped for lack of approval into exit 7 when
// --strict is set. The plan was already printed.
func strictHooksStatus(f *flags, hp *core.HooksPlan, jsonOut bool) error {
	if hp == nil || !f.bools["strict"] || hp.Untrusted == 0 {
		return nil
	}
	return statusOnlyAfter(jsonOut, ExitUnauthorized, fmt.Sprintf("%d hook(s) need approval (synca hooks trust <id>)", hp.Untrusted))
}

func printPlan(plan *core.SyncPlan) {
	fmt.Printf("Sync plan (scope=%s, actions=%d):\n", plan.Scope, len(plan.Actions))
	for i, a := range plan.Actions {
		fmt.Printf("  %d. %s\n", i+1, jsonCompact(a))
	}
}

func printManagePlan(plan *core.ManagePlan) {
	fmt.Printf("Manage plan (scope=%s, dry_run=%t, actions=%d):\n", plan.Scope, plan.DryRun, len(plan.Actions))
	for _, n := range plan.Notes {
		fmt.Println("  note:", n)
	}
	for i, a := range plan.Actions {
		fmt.Printf("  %d. %s\n", i+1, jsonCompact(a))
	}
}

func printPlanResult(log []string, dry bool, extra string) error {
	if dry {
		if extra != "" {
			fmt.Println(extra)
		}
		fmt.Println("(dry-run; no changes)")
		return nil
	}
	for _, line := range log {
		fmt.Println(" ", line)
	}
	return nil
}

func resolveCLIConflicts(plan *core.SyncPlan, onConflict string, dry bool) (*core.ConflictDecisions, error) {
	policy, ok := core.ParseConflictPolicy(onConflict)
	if !ok {
		return nil, fmt.Errorf("invalid --on-conflict '%s' (use skip|keep-source|keep-target)", onConflict)
	}
	hasConflict := false
	for _, a := range plan.Actions {
		if a.Kind == "conflict_skill" || a.Kind == "conflict_mcp" {
			hasConflict = true
			break
		}
	}
	if hasConflict && !dry && onConflict == "skip" && stdinIsTerminal() {
		fmt.Fprintln(os.Stderr, "Conflicts detected. Choose policy:")
		fmt.Fprintln(os.Stderr, "  [s] skip (default)")
		fmt.Fprintln(os.Stderr, "  [a] keep-source")
		fmt.Fprintln(os.Stderr, "  [b] keep-target")
		fmt.Fprint(os.Stderr, "> ")
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		choice := strings.TrimSpace(line)
		if choice == "" {
			policy = core.ConflictSkip
		} else if p, ok := core.ParseConflictPolicy(choice); ok {
			policy = p
		} else {
			return nil, fmt.Errorf("unknown conflict choice '%s'", choice)
		}
	}
	return core.NewDecisions(policy), nil
}

func confirmPurge(name string) (bool, error) {
	fmt.Fprintf(os.Stderr, "PURGE skill '%s' will DELETE the canonical tree and unlink all agents.\n", name)
	fmt.Fprintln(os.Stderr, "Type the skill name again to confirm, or press Enter to cancel:")
	fmt.Fprint(os.Stderr, "> ")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil {
		return false, err
	}
	t := strings.TrimSpace(line)
	return t == name || t == core.NormalizeKey(name), nil
}

func runProvider(args []string) error {
	if hasHelp(args) {
		printProviderHelp()
		return nil
	}
	jsonOut := jsonIn(args)
	if len(args) == 0 || args[0] != "clear" {
		return failUsage(jsonOut, "usage: synca provider clear <name> [--scope --cwd --all-mcp --yes --dry-run]", "see: synca provider --help")
	}
	f := parseFlags(args[1:], commonBool)
	jsonOut = f.bools["json"]
	if bad := f.unknownFlag(allow("scope", "cwd", "all-mcp", "yes", "dry-run", "json", "help")); bad != "" {
		return failUsage(jsonOut, "unknown flag "+quoteArg("--"+bad), "see: synca provider --help")
	}
	if len(f.pos) < 1 {
		return failUsage(jsonOut, "usage: synca provider clear <name> [--scope --cwd --all-mcp --yes --dry-run]", "see: synca provider --help")
	}
	scope, err := scopeOf(f)
	if err != nil {
		return failUsage(jsonOut, err.Error(), "see: synca provider --help")
	}
	dry, yes := f.bools["dry-run"], f.bools["yes"]
	if !dry && !yes {
		return failNeedsConfirm(jsonOut, "refusing to delete provider data without --yes", "pass --yes")
	}
	log, err := core.ClearProvider(scope, cwdOf(f), f.pos[0], dry, f.bools["all-mcp"])
	if err != nil {
		return asCommandErr(jsonOut, err)
	}
	if log == nil {
		log = []string{}
	}
	if jsonOut {
		return writeJSON(providerDocument{
			DryRun:   dry,
			Scope:    scope.String(),
			Provider: f.pos[0],
			Lines:    log,
		})
	}
	for _, line := range log {
		fmt.Println(line)
	}
	return nil
}
