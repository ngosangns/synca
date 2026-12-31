package cli

import (
	"fmt"
	"strings"

	"github.com/ngosangns/synca/go/internal/core"
)

// reflect mirrors one scope's skills, MCP servers, instructions and hooks into
// another folder on this machine, for example an agent bot folder.

type reflectDocument struct {
	DryRun     bool                 `json:"dryRun"`
	Target     string               `json:"target"`
	Scope      string               `json:"scope"`
	SourceRoot string               `json:"sourceRoot"`
	Kinds      []string             `json:"kinds"`
	Actions    []core.ReflectAction `json:"actions"`
	Notes      []string             `json:"notes,omitempty"`
	Hooks      *hooksPlanDocument   `json:"hooks,omitempty"`
}

type reflectAppliedDocument struct {
	reflectDocument
	Applied []string `json:"applied"`
}

type reflectListDocument struct {
	Reflections []core.Reflection `json:"reflections"`
}

type reflectSyncAllDocument struct {
	DryRun  bool                     `json:"dryRun"`
	Targets []reflectAppliedDocument `json:"targets"`
}

func reflectDoc(plan *core.ReflectPlan, dry bool, hooks *hooksPlanDocument) reflectDocument {
	actions := plan.Actions
	if actions == nil {
		actions = []core.ReflectAction{}
	}
	notes := plan.Notes
	if notes == nil {
		notes = []string{}
	}
	return reflectDocument{
		DryRun:     dry,
		Target:     plan.Target,
		Scope:      plan.Scope,
		SourceRoot: plan.SourceRoot,
		Kinds:      plan.Kinds,
		Actions:    actions,
		Notes:      notes,
		Hooks:      hooks,
	}
}

func printReflectHelp() {
	fmt.Print(`USAGE:
  synca reflect add <target-folder> [--scope user|project] [--cwd <dir>] [--kinds skills,mcp,instructions,hooks] [--on-conflict skip|keep-source|keep-target] [--yes] [--dry-run] [--json]
  synca reflect list [--json]
  synca reflect sync [<target-folder>] [--on-conflict skip|keep-source|keep-target] [--yes] [--dry-run] [--json]
  synca reflect remove <target-folder> [--yes] [--dry-run] [--json]

Reflect mirrors one scope's skills, MCP servers, instructions and hooks into
another folder on this machine, for example an agent bot folder. The source
stays canonical: skills are links into the scope's homes, instructions become a
managed block in the target's AGENTS.md, hooks go to the target's Claude
settings, MCP servers into <target>/.mcp.json. Files the target already had are
never overwritten; they are reported as conflicts. add stores the reflection,
sync re-runs it after the source changed, remove undoes what reflect wrote.

  --kinds                   comma separated: skills,mcp,instructions,hooks (default: all)
  --on-conflict keep-source overwrites a conflicting target entry (needs --yes off a TTY)
`)
}

func runReflect(args []string) error {
	if len(args) == 0 {
		return failUsage(jsonIn(args), "usage: synca reflect <add|list|sync|remove>", "see: synca reflect --help")
	}
	if isHelp(args[0]) || (len(args) > 1 && hasHelp(args[1:])) {
		printReflectHelp()
		return nil
	}
	switch args[0] {
	case "add":
		return runReflectAdd(args[1:])
	case "list":
		return runReflectList(args[1:])
	case "sync":
		return runReflectSync(args[1:])
	case "remove":
		return runReflectRemove(args[1:])
	}
	return failUsage(jsonIn(args), fmt.Sprintf("unknown reflect command '%s' (use add|list|sync|remove)", args[0]), "see: synca reflect --help")
}

func runReflectAdd(args []string) error {
	f := parseFlags(args, commonBool)
	jsonOut := f.bools["json"]
	if bad := f.unknownFlag(allow("scope", "cwd", "kinds", "on-conflict", "yes", "dry-run", "json")); bad != "" {
		return failUsage(jsonOut, "unknown flag "+quoteArg("--"+bad), "see: synca reflect --help")
	}
	if len(f.pos) != 1 {
		return failUsage(jsonOut, "usage: synca reflect add <target-folder>", "see: synca reflect --help")
	}
	scope, err := scopeOf(f)
	if err != nil {
		return failUsage(jsonOut, err.Error(), "see: synca reflect --help")
	}
	kinds, err := core.ParseReflectKinds(f.str("kinds", ""))
	if err != nil {
		return failUsage(jsonOut, err.Error(), "see: synca reflect --help")
	}
	policy, ok := core.ParseConflictPolicy(f.str("on-conflict", "skip"))
	if !ok {
		return failUsage(jsonOut, fmt.Sprintf("invalid --on-conflict '%s' (use skip|keep-source|keep-target)", f.str("on-conflict", "")), "see: synca reflect --help")
	}
	dry := f.bools["dry-run"]
	plan, rec, err := core.PlanReflectAdd(scope, cwdOf(f), f.pos[0], kinds, policy)
	if err != nil {
		return asCommandErr(jsonOut, err)
	}
	plan.DryRun = dry
	if err := confirmReflectWrite(jsonOut, policy, dry, f.bools["yes"]); err != nil {
		return err
	}
	return applyReflect(jsonOut, plan, rec, dry, policy)
}

func runReflectList(args []string) error {
	f := parseFlags(args, commonBool)
	jsonOut := f.bools["json"]
	if bad := f.unknownFlag(allow("json")); bad != "" {
		return failUsage(jsonOut, "unknown flag "+quoteArg("--"+bad), "see: synca reflect --help")
	}
	recs, err := core.LoadReflections()
	if err != nil {
		return asCommandErr(jsonOut, err)
	}
	if recs == nil {
		recs = []core.Reflection{}
	}
	if jsonOut {
		return writeJSON(reflectListDocument{Reflections: recs})
	}
	for _, r := range recs {
		fmt.Printf("%s  (%s)  from %s  kinds=%s\n", r.Target, r.Scope, r.SourceRoot, strings.Join(r.Kinds, ","))
	}
	return nil
}

func runReflectSync(args []string) error {
	f := parseFlags(args, commonBool)
	jsonOut := f.bools["json"]
	if bad := f.unknownFlag(allow("on-conflict", "yes", "dry-run", "json")); bad != "" {
		return failUsage(jsonOut, "unknown flag "+quoteArg("--"+bad), "see: synca reflect --help")
	}
	policy, ok := core.ParseConflictPolicy(f.str("on-conflict", "skip"))
	if !ok {
		return failUsage(jsonOut, fmt.Sprintf("invalid --on-conflict '%s' (use skip|keep-source|keep-target)", f.str("on-conflict", "")), "see: synca reflect --help")
	}
	dry := f.bools["dry-run"]
	if len(f.pos) > 0 {
		rec := core.FindReflection(f.pos[0])
		if rec == nil {
			return failCode(jsonOut, ExitUnavailable, "no reflection for "+f.pos[0]+" (see: synca reflect list)", "")
		}
		return syncOneReflection(jsonOut, *rec, policy, dry, f.bools["yes"])
	}
	recs, err := core.LoadReflections()
	if err != nil {
		return asCommandErr(jsonOut, err)
	}
	if len(recs) == 0 {
		if jsonOut {
			return writeJSON(reflectSyncAllDocument{DryRun: dry, Targets: []reflectAppliedDocument{}})
		}
		fmt.Println("no reflections stored (see: synca reflect add)")
		return nil
	}
	if err := confirmReflectWrite(jsonOut, policy, dry, f.bools["yes"]); err != nil {
		return err
	}
	docs := []reflectAppliedDocument{}
	var failures []error
	for _, rec := range recs {
		res, err := syncReflectionDoc(rec, policy, dry)
		if res.ok {
			docs = append(docs, res.doc)
		}
		if err != nil {
			failures = append(failures, err)
		}
	}
	if jsonOut {
		if err := writeJSON(reflectSyncAllDocument{DryRun: dry, Targets: docs}); err != nil {
			return err
		}
	}
	if len(failures) > 0 {
		return failCode(jsonOut, ExitFailed, joinReflectErrors(failures), "")
	}
	if !jsonOut {
		fmt.Printf("synced %d reflection(s)\n", len(docs))
	}
	return nil
}

func runReflectRemove(args []string) error {
	f := parseFlags(args, commonBool)
	jsonOut := f.bools["json"]
	if bad := f.unknownFlag(allow("yes", "dry-run", "json")); bad != "" {
		return failUsage(jsonOut, "unknown flag "+quoteArg("--"+bad), "see: synca reflect --help")
	}
	if len(f.pos) != 1 {
		return failUsage(jsonOut, "usage: synca reflect remove <target-folder>", "see: synca reflect --help")
	}
	rec := core.FindReflection(f.pos[0])
	if rec == nil {
		return failCode(jsonOut, ExitUnavailable, "no reflection for "+f.pos[0]+" (see: synca reflect list)", "")
	}
	dry := f.bools["dry-run"]
	plan, err := core.PlanReflectRemove(*rec)
	if err != nil {
		return asCommandErr(jsonOut, err)
	}
	plan.DryRun = dry
	if !dry && !f.bools["yes"] && !stdinIsTerminal() {
		return failNeedsConfirm(jsonOut, "reflect remove undoes what reflect wrote in "+rec.Target, "pass --yes")
	}
	r := *rec
	if err := applyReflectRemove(jsonOut, plan, &r, dry); err != nil {
		return err
	}
	if !dry {
		if err := core.ForgetReflection(rec.Target); err != nil {
			return asCommandErr(jsonOut, err)
		}
	}
	return nil
}

// confirmReflectWrite asks for --yes off a TTY when keep-source may overwrite
// something the target already had.
func confirmReflectWrite(jsonOut bool, policy core.ConflictPolicy, dry, yes bool) error {
	if dry || policy != core.ConflictKeepSource || yes || stdinIsTerminal() {
		return nil
	}
	return failNeedsConfirm(jsonOut, "reflect --on-conflict keep-source overwrites skill or MCP data in the target", "pass --yes")
}

// applyReflect applies an add or sync plan and saves the reflection.
func applyReflect(jsonOut bool, plan *core.ReflectPlan, rec *core.Reflection, dry bool, policy core.ConflictPolicy) error {
	var log []string
	if !dry {
		lines, err := core.ApplyReflectPlan(plan, rec)
		log = lines
		if err != nil {
			return applyFailed(jsonOut, log, err)
		}
		rec.Kinds = plan.Kinds
		if err := core.SaveReflection(*rec); err != nil {
			return asCommandErr(jsonOut, err)
		}
	}
	if jsonOut {
		return writeJSON(reflectAppliedDocument{reflectDocument: reflectDoc(plan, dry, reflectHooksDoc(plan, policy, dry)), Applied: log})
	}
	printReflectPlan(plan, log)
	return nil
}

func applyReflectRemove(jsonOut bool, plan *core.ReflectPlan, rec *core.Reflection, dry bool) error {
	var log []string
	if !dry {
		lines, err := core.ApplyReflectRemove(plan, rec)
		log = lines
		if err != nil {
			return applyFailed(jsonOut, log, err)
		}
	}
	if jsonOut {
		return writeJSON(reflectAppliedDocument{reflectDocument: reflectDoc(plan, dry, nil), Applied: log})
	}
	printReflectPlan(plan, log)
	return nil
}

// syncOneReflection re-runs one stored reflection, the body of reflect sync
// with a target argument.
func syncOneReflection(jsonOut bool, rec core.Reflection, policy core.ConflictPolicy, dry, yes bool) error {
	if err := confirmReflectWrite(jsonOut, policy, dry, yes); err != nil {
		return err
	}
	res, err := syncReflectionDoc(rec, policy, dry)
	if res.plan != nil && jsonOut {
		return writeJSON(res.doc)
	}
	if res.plan == nil {
		return asCommandErr(jsonOut, err)
	}
	if err != nil {
		return applyFailed(jsonOut, res.applied, err)
	}
	if jsonOut {
		return writeJSON(res.doc)
	}
	printReflectPlan(res.plan, res.applied)
	return nil
}

type reflectSyncResult struct {
	doc     reflectAppliedDocument
	plan    *core.ReflectPlan
	applied []string
	ok      bool
}

// syncReflectionDoc plans and applies one stored reflection. The error is
// returned separately so reflect sync of every target reports each one.
func syncReflectionDoc(rec core.Reflection, policy core.ConflictPolicy, dry bool) (reflectSyncResult, error) {
	plan, err := core.PlanReflectSync(rec, policy)
	if err != nil {
		return reflectSyncResult{}, err
	}
	plan.DryRun = dry
	var log []string
	if !dry {
		log, err = core.ApplyReflectPlan(plan, &rec)
		if err != nil {
			return reflectSyncResult{doc: reflectAppliedDocument{reflectDocument: reflectDoc(plan, dry, reflectHooksDoc(plan, policy, dry)), Applied: log}, plan: plan, applied: log}, err
		}
		rec.Kinds = plan.Kinds
		if err := core.SaveReflection(rec); err != nil {
			return reflectSyncResult{plan: plan, applied: log}, err
		}
	}
	doc := reflectAppliedDocument{reflectDocument: reflectDoc(plan, dry, reflectHooksDoc(plan, policy, dry)), Applied: log}
	return reflectSyncResult{doc: doc, plan: plan, applied: log, ok: true}, nil
}

func reflectHooksDoc(plan *core.ReflectPlan, policy core.ConflictPolicy, dry bool) *hooksPlanDocument {
	if plan.Hooks == nil {
		return nil
	}
	d := hooksPlanDoc(plan.Hooks, policy.String(), dry, nil)
	return &d
}

func printReflectPlan(plan *core.ReflectPlan, applied []string) {
	fmt.Printf("Reflect plan (target=%s, scope=%s, actions=%d):\n", plan.Target, plan.Scope, len(plan.Actions))
	for _, n := range plan.Notes {
		fmt.Println("  note:", n)
	}
	for i, a := range plan.Actions {
		fmt.Printf("  %d. %s\n", i+1, jsonCompact(a))
	}
	if plan.Hooks != nil {
		fmt.Println("hooks:")
		printHooksPlan(plan.Hooks, nil, plan.DryRun)
	}
	if plan.DryRun {
		fmt.Println("(dry-run; no changes)")
		return
	}
	for _, line := range applied {
		fmt.Println(" ", line)
	}
}

func joinReflectErrors(errs []error) string {
	if len(errs) == 1 {
		return errs[0].Error()
	}
	msg := ""
	for _, e := range errs {
		msg += e.Error() + "; "
	}
	return fmt.Sprintf("%d reflection(s) failed: %s", len(errs), msg)
}
