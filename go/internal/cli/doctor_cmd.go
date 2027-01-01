package cli

import (
	"fmt"

	"github.com/ngosangns/synca/go/internal/core"
)

func printDoctorHelp() {
	fmt.Print(`USAGE:
  synca doctor [--scope user|project] [--cwd <dir>] [--agents <list>] [--json]

Read-only. Reports skill drift (a real agent directory whose content differs
from canonical), dangling symlinks, missing agent links, duplicates (a skill an
agent loads twice because it reads the shared .agents/skills folder and its own
skills folder also holds it), and MCP entries that differ between the hub and
an agent. --agents limits findings to those agents; hub findings remain
visible. Without --agents, macOS app disabled-provider preferences are honored
when available. Exit 0 when clean, 8 when anything differs.
`)
}

func runDoctor(args []string) error {
	if hasHelp(args) {
		printDoctorHelp()
		return nil
	}
	f := parseFlags(args, commonBool)
	jsonOut := f.bools["json"]
	if bad := f.unknownFlag(allow("scope", "cwd", "agents", "json", "help")); bad != "" {
		return failUsage(jsonOut, "unknown flag "+quoteArg("--"+bad), "see: synca doctor --help")
	}
	if len(f.pos) > 0 {
		return failUsage(jsonOut, "usage: synca doctor [--scope --cwd --agents --json]", "see: synca doctor --help")
	}
	scope, err := scopeOf(f)
	if err != nil {
		return failUsage(jsonOut, err.Error(), "see: synca doctor --help")
	}
	filter, err := agentsFilter(f)
	if err != nil {
		return failUsage(jsonOut, err.Error(), "see: synca doctor --help")
	}
	if _, explicit := f.vals["agents"]; !explicit {
		filter = doctorPreference()
	}
	report, err := core.Doctor(scope, cwdOf(f), filter)
	if err != nil {
		return asCommandErr(jsonOut, err)
	}
	if jsonOut {
		if err := writeJSON(report); err != nil {
			return err
		}
	} else {
		printDoctor(report)
	}
	if !report.OK {
		return statusOnly(ExitConflict)
	}
	return nil
}

func printDoctor(report *core.DoctorReport) {
	n := len(report.Drift) + len(report.Dangling) + len(report.Missing) + len(report.Duplicates) + len(report.MCP)
	if n == 0 {
		fmt.Printf("doctor %s: clean\n", report.Scope)
		return
	}
	fmt.Printf("doctor %s: %d issue(s)\n", report.Scope, n)
	for _, item := range report.Drift {
		fmt.Printf("drift %s %s %s differs\n", item.Agent, item.Skill, item.Path)
	}
	for _, item := range report.Dangling {
		target := item.Target
		if target == "" {
			target = "?"
		}
		fmt.Printf("dangling %s %s %s -> %s\n", item.Agent, item.Skill, item.Path, target)
	}
	for _, item := range report.Missing {
		fmt.Printf("missing %s %s %s\n", item.Agent, item.Skill, item.Path)
	}
	for _, item := range report.Duplicates {
		fmt.Printf("duplicate %s %s %s: %s\n", item.Agent, item.Skill, item.Path, item.Reason)
	}
	for _, item := range report.MCP {
		name := item.Server
		if name == "" {
			name = "-"
		}
		fmt.Printf("mcp %s %s %s %s\n", item.Agent, name, item.Path, item.Reason)
	}
}
