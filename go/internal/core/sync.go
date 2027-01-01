package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/ngosangns/synca/go/internal/logx"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/BurntSushi/toml"
)

// SyncAction carries the union of all serde variants; Kind is the snake_case
// tag emitted as `"kind"` and only the fields of that variant are populated.
type SyncAction struct {
	Kind         string   `json:"kind"`
	From         string   `json:"from,omitempty"`
	To           string   `json:"to,omitempty"`
	Link         string   `json:"link,omitempty"`
	Target       string   `json:"target,omitempty"`
	SkillKey     string   `json:"skill_key,omitempty"`
	Agent        string   `json:"agent,omitempty"`
	Path         string   `json:"path,omitempty"`
	Reason       string   `json:"reason,omitempty"`
	Paths        []string `json:"paths,omitempty"`
	Hashes       []string `json:"hashes,omitempty"`
	Hub          string   `json:"hub,omitempty"`
	Server       string   `json:"server,omitempty"`
	SourceAgent  string   `json:"source_agent,omitempty"`
	Fingerprints []string `json:"fingerprints,omitempty"`
}

// MarshalJSON emits per-variant field order identical to the serde enum
// (tagged "kind"), so dry-run text output is stable.
func (a SyncAction) MarshalJSON() ([]byte, error) {
	type j struct {
		Kind         string   `json:"kind"`
		From         string   `json:"from,omitempty"`
		To           string   `json:"to,omitempty"`
		Link         string   `json:"link,omitempty"`
		Target       string   `json:"target,omitempty"`
		Path         string   `json:"path,omitempty"`
		SkillKey     string   `json:"skill_key,omitempty"`
		Agent        string   `json:"agent,omitempty"`
		Reason       string   `json:"reason,omitempty"`
		Paths        []string `json:"paths,omitempty"`
		Hashes       []string `json:"hashes,omitempty"`
		Hub          string   `json:"hub,omitempty"`
		Server       string   `json:"server,omitempty"`
		SourceAgent  string   `json:"source_agent,omitempty"`
		Fingerprints []string `json:"fingerprints,omitempty"`
	}
	switch a.Kind {
	case "skip_same", "repair_skill_frontmatter":
		return json.Marshal(j{Kind: a.Kind, Path: a.Path, SkillKey: a.SkillKey, Reason: a.Reason})
	case "write_mcp_server":
		return json.Marshal(struct {
			Kind   string `json:"kind"`
			Path   string `json:"path"`
			Agent  string `json:"agent"`
			Server string `json:"server"`
		}{a.Kind, a.Path, a.Agent, a.Server})
	case "skip_mcp_same":
		return json.Marshal(struct {
			Kind   string `json:"kind"`
			Path   string `json:"path"`
			Server string `json:"server"`
			Reason string `json:"reason"`
		}{a.Kind, a.Path, a.Server, a.Reason})
	case "ensure_mcp_hub":
		return json.Marshal(struct {
			Kind        string `json:"kind"`
			Hub         string `json:"hub"`
			Server      string `json:"server"`
			SourceAgent string `json:"source_agent"`
		}{a.Kind, a.Hub, a.Server, a.SourceAgent})
	default:
		return json.Marshal(j{
			Kind: a.Kind, From: a.From, To: a.To, Link: a.Link, Target: a.Target,
			Path: a.Path, SkillKey: a.SkillKey, Agent: a.Agent, Reason: a.Reason,
			Paths: a.Paths, Hashes: a.Hashes, Hub: a.Hub, Server: a.Server,
			SourceAgent: a.SourceAgent, Fingerprints: a.Fingerprints,
		})
	}
}

type SyncPlan struct {
	Scope   string       `json:"scope"`
	DryRun  bool         `json:"dry_run"`
	Actions []SyncAction `json:"actions"`
}

func PlanSyncSkills(scope Scope, cwd string, agentsFilter []AgentKind, onlyKey string) (*SyncPlan, error) {
	skills := ScanSkills(scope, cwd)
	if scope == ScopeProject && InstalledSkillsDir(scope, cwd) == "" {
		return nil, fmt.Errorf("no project root for project scope")
	}

	plan := &SyncPlan{Scope: scope.String(), DryRun: true, Actions: []SyncAction{}}

	for _, skill := range skills {
		if onlyKey != "" && skill.Key != NormalizeKey(onlyKey) && skill.DisplayName != onlyKey {
			continue
		}
		if skill.Mismatch {
			var paths, hashes []string
			for _, p := range skill.Presence {
				paths = append(paths, p.Path)
				hashes = append(hashes, p.ContentHash)
			}
			plan.Actions = append(plan.Actions, SyncAction{
				Kind: "conflict_skill", SkillKey: skill.Key, Paths: paths, Hashes: hashes,
			})
			continue
		}

		remote := skillIsRemote(skill.Origin)
		canonical := SkillOriginalDir(scope, cwd, remote)
		foreign := SkillOriginalDir(scope, cwd, !remote)
		source := pickPresence(skill.Presence, canonical, skill.Key)
		if source == nil {
			// Only dangling links exist: there is no content to copy. Copying from
			// them would create an empty canonical skill.
			plan.Actions = append(plan.Actions, SyncAction{
				Kind: "skip_same", Path: skill.Presence[0].Path, SkillKey: skill.Key,
				Reason: "only dangling links exist; restore the skill or delete the dead links",
			})
			continue
		}
		canonSkill := filepath.Join(canonical, skill.Key)
		sourceReal := source.Path
		if source.IsSymlink {
			if r, err := filepath.EvalSymlinks(source.Path); err == nil {
				sourceReal = r
			}
		}

		// A dead or missing canonical entry is replaced by a real copy first.
		create := false
		if _, err := os.Lstat(canonSkill); os.IsNotExist(err) || isDanglingLink(canonSkill) {
			create = true
		}
		if create {
			plan.Actions = append(plan.Actions, SyncAction{
				Kind: "ensure_canonical_copy", From: sourceReal, To: canonSkill, SkillKey: skill.Key,
			})
		} else {
			same := canonSame(sourceReal, canonSkill)
			if !same {
				plan.Actions = append(plan.Actions, SyncAction{
					Kind: "skip_same", Path: canonSkill, SkillKey: skill.Key,
					Reason: "canonical already present",
				})
			}
		}

		// compare is what a second copy must equal to be redundant.
		compare := canonSkill
		if _, err := os.Stat(canonSkill); err != nil {
			compare = sourceReal
		}
		foreignSkill := filepath.Join(foreign, skill.Key)
		drop := shouldDropForeign(foreignSkill, canonSkill, compare, create)
		for _, t := range skillSyncTargets(scope, cwd, canonical, foreign, agentsFilter) {
			link := filepath.Join(t.Path, skill.Key)
			keep := func(reason string) {
				plan.Actions = append(plan.Actions, SyncAction{
					Kind: "skip_same", Path: link, SkillKey: skill.Key, Reason: reason,
				})
			}
			relink := func() {
				plan.Actions = append(plan.Actions, SyncAction{
					Kind: "symlink_skill", Link: link, Target: canonSkill,
					SkillKey: skill.Key, Agent: t.Agent.String(),
				})
			}
			differs := fmt.Sprintf("path exists for %s (not overwriting; resolve manually)", t.Agent)
			st, err := os.Lstat(link)
			switch {
			case err != nil:
				relink()
			case st.Mode()&os.ModeSymlink != 0:
				dest, _ := linkDestination(link)
				switch {
				// A dead link to the canonical path is healed by restoring that path.
				case directLink(dest, canonSkill):
					keep(fmt.Sprintf("already linked for %s", t.Agent))
				case linkReplaceable(link, canonSkill, compare):
					relink()
				default:
					keep(differs)
				}
			case movable(link, compare):
				relink()
			default:
				keep(differs)
			}
		}
		// Last, so the agent links no longer go through the copy being dropped.
		if drop {
			plan.Actions = append(plan.Actions, SyncAction{
				Kind: "unlink_skill", Path: foreignSkill, SkillKey: skill.Key,
			})
		}
	}
	return plan, nil
}

// HashDangling marks a symlink whose target cannot be resolved. It carries no
// content, so it never counts towards a content mismatch.
const HashDangling = "dangling"

// isDanglingLink reports whether path is a symlink that cannot be resolved
// (missing target or a symlink loop).
func isDanglingLink(path string) bool {
	fi, err := os.Lstat(path)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		return false
	}
	_, err = os.Stat(path)
	return err != nil
}

// physicalPath resolves symlinks in the parent directory only, so a path can be
// compared even when the final component is a dangling or looping link.
func physicalPath(p string) string {
	dir, base := filepath.Split(filepath.Clean(p))
	if d, err := filepath.EvalSymlinks(dir); err == nil {
		dir = d
	}
	return filepath.Join(dir, base)
}

// rootAliasesCanonical reports whether an agent skills root is the store
// reached through a symlink (e.g. .cursor/skills -> ../.synca/local/skills).
func rootAliasesCanonical(root, canonical string) bool {
	a, ea := filepath.EvalSymlinks(root)
	b, eb := filepath.EvalSymlinks(canonical)
	return ea == nil && eb == nil && a == b && filepath.Clean(root) != filepath.Clean(canonical)
}

func canonSame(a, b string) bool {
	ra, ea := filepath.EvalSymlinks(a)
	rb, eb := filepath.EvalSymlinks(b)
	return ea == nil && eb == nil && ra == rb
}

// pickPresence returns the copy to sync from. The store wins when it has
// content, and in it the folder named for the skill: another folder there can
// claim the same name, and which is read first must not decide. Otherwise the
// first live copy wins. Dangling links never qualify.
// Two presences can both be tagged agents (the store and the .agents mirror).
func pickPresence(p []SkillPresence, canonical, key string) *SkillPresence {
	var stored, live *SkillPresence
	for i := range p {
		if p[i].ContentHash == HashDangling {
			continue
		}
		if pathsEqual(filepath.Dir(p[i].Path), canonical) {
			if NormalizeKey(filepath.Base(p[i].Path)) == key {
				return &p[i]
			}
			if stored == nil {
				stored = &p[i]
			}
		}
		if live == nil {
			live = &p[i]
		}
	}
	if stored != nil {
		return stored
	}
	return live
}

func pickMcpPresence(p []McpPresence, hub string) *McpPresence {
	for i := range p {
		if pathsEqual(p[i].Path, hub) {
			return &p[i]
		}
	}
	if len(p) > 0 {
		return &p[0]
	}
	return nil
}

func preferSkill(p []SkillPresence, canonical, key string) *SkillPresence {
	if chosen := pickPresence(p, canonical, key); chosen != nil {
		return chosen
	}
	return &p[0]
}

func preferMcp(p []McpPresence, hub string) *McpPresence {
	if chosen := pickMcpPresence(p, hub); chosen != nil {
		return chosen
	}
	return &p[0]
}

func skillSyncTargets(scope Scope, cwd, canonical, foreign string, agentsFilter []AgentKind) []agentPath {
	var targets []agentPath
	readers := hubReaders()
	hub := InstalledSkillsDir(scope, cwd)
	for _, r := range SkillRoots(scope, cwd) {
		if pathsEqual(r.Path, canonical) || pathsEqual(r.Path, foreign) {
			continue
		}
		// A hub reader already loads a hub skill through .agents/skills; a link
		// in its own directory would load it twice. Local skills stay linked:
		// the hub does not serve those.
		if readers[r.Agent] && pathsEqual(canonical, hub) {
			continue
		}
		if agentsFilter != nil && !agentIn(r.Agent, agentsFilter) {
			continue
		}
		if rootAliasesCanonical(r.Path, canonical) || rootAliasesCanonical(r.Path, foreign) {
			continue
		}
		targets = append(targets, r)
	}
	return targets
}

func mcpSyncWriters(scope Scope, cwd, hub, foreign string, agentsFilter []AgentKind) []agentPath {
	var writers []agentPath
	for _, r := range McpConfigPaths(scope, cwd) {
		if pathsEqual(r.Path, hub) || pathsEqual(r.Path, foreign) {
			continue
		}
		if agentsFilter != nil && !agentIn(r.Agent, agentsFilter) {
			continue
		}
		writers = append(writers, r)
	}
	return writers
}

// shouldDropForeign reports whether the copy in the other home is redundant.
// creating says the canonical entry is about to become a real copy, so what it
// points through now does not matter.
func shouldDropForeign(link, canonSkill, compare string, creating bool) bool {
	fi, err := os.Lstat(link)
	if err != nil {
		return false
	}
	if !creating && (dependsOn(canonSkill, link) || dependsOn(compare, link) && !pathsEqual(link, compare)) {
		return false
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return isDanglingLink(link) || canonSame(link, canonSkill) || sameTree(link, compare)
	}
	return movable(link, compare)
}

func PlanSyncMcp(scope Scope, cwd string, agentsFilter []AgentKind, onlyKey string) (*SyncPlan, error) {
	mcps := ScanMcp(scope, cwd)
	if scope == ScopeProject && InstalledMcpPath(scope, cwd) == "" {
		return nil, fmt.Errorf("no project root for project scope")
	}

	plan := &SyncPlan{Scope: scope.String(), DryRun: true, Actions: []SyncAction{}}
	for _, entry := range mcps {
		if onlyKey != "" && entry.Key != NormalizeKey(onlyKey) {
			continue
		}
		if entry.Mismatch {
			var fps []string
			for _, p := range entry.Presence {
				fps = append(fps, p.Fingerprint)
			}
			plan.Actions = append(plan.Actions, SyncAction{
				Kind: "conflict_mcp", Server: entry.Key, Fingerprints: fps,
			})
			continue
		}
		installed := mcpIsInstalled(entry.SourceType)
		hub := McpOriginalPath(scope, cwd, installed)
		foreign := McpOriginalPath(scope, cwd, !installed)
		source := pickMcpPresence(entry.Presence, hub)
		if source == nil {
			continue
		}
		plan.Actions = append(plan.Actions, SyncAction{
			Kind: "ensure_mcp_hub", Hub: hub, Server: entry.Key, SourceAgent: source.Agent,
		})
		if findMcpAtPath(entry.Presence, foreign) != nil {
			plan.Actions = append(plan.Actions, SyncAction{
				Kind: "remove_mcp_hub", Hub: foreign, Server: entry.Key,
			})
		}
		for _, w := range mcpSyncWriters(scope, cwd, hub, foreign, agentsFilter) {
			if p := findMcpAtPath(entry.Presence, w.Path); p != nil && p.Fingerprint == source.Fingerprint {
				plan.Actions = append(plan.Actions, SyncAction{
					Kind: "skip_mcp_same", Path: w.Path, Server: entry.Key,
					Reason: fmt.Sprintf("already present for %s", w.Agent),
				})
				continue
			}
			plan.Actions = append(plan.Actions, SyncAction{
				Kind: "write_mcp_server", Path: w.Path, Agent: w.Agent.String(), Server: entry.Key,
			})
		}
	}
	return plan, nil
}

func findMcpAtPath(p []McpPresence, path string) *McpPresence {
	for i := range p {
		if pathsEqual(p[i].Path, path) {
			return &p[i]
		}
	}
	return nil
}

// ApplyPlan runs every action. A failed action does not stop the others: it is
// logged, later steps for the same skill are skipped (a link to a missing copy
// would replace the agent's real directory), and all failures are returned
// together with the log of what did happen.
func ApplyPlan(plan *SyncPlan, cwd string, scope Scope, decisions *ConflictDecisions) ([]string, error) {
	unlock, err := lockWrites()
	if err != nil {
		return nil, err
	}
	defer unlock()
	var log []string
	var failures []error
	failedSkills := map[string]bool{}
	logx.Info("apply plan", "scope", scope, "cwd", cwd, "actions", len(plan.Actions))
	skills := ScanSkills(scope, cwd)
	skillByKey := map[string]*SkillEntry{}
	for i := range skills {
		skillByKey[skills[i].Key] = &skills[i]
	}
	mcps := ScanMcp(scope, cwd)
	mcpByKey := map[string]*McpEntry{}
	for i := range mcps {
		mcpByKey[mcps[i].Key] = &mcps[i]
	}

	ensureInstalledGitignored(scope, cwd)
	skillSource := map[string]string{}
	for _, s := range skills {
		p := pickPresence(s.Presence, SkillOriginalDir(scope, cwd, skillIsRemote(s.Origin)), s.Key)
		if p == nil {
			continue
		}
		real := p.Path
		if p.IsSymlink {
			if r, err := filepath.EvalSymlinks(p.Path); err == nil {
				real = r
			}
		}
		skillSource[s.Key] = real
	}
	mcpSource := map[string]*McpNormalized{}
	for _, m := range mcps {
		hub := McpOriginalPath(scope, cwd, mcpIsInstalled(m.SourceType))
		if p := pickMcpPresence(m.Presence, hub); p != nil {
			mcpSource[m.Key] = p.Normalized
		}
	}

	apply := func(a SyncAction) ([]string, error) {
		var out []string
		switch a.Kind {
		case "conflict_skill":
			if decisions.ForSkill(a.SkillKey) == ConflictSkip {
				return append(out, fmt.Sprintf("conflict skipped (skill): %s", a.SkillKey)), nil
			}
			entry := skillByKey[a.SkillKey]
			if entry == nil {
				return append(out, fmt.Sprintf("conflict skill missing from inventory: %s", a.SkillKey)), nil
			}
			return resolveSkillConflict(scope, cwd, entry, decisions.ForSkill(a.SkillKey), decisions.Agents)
		case "conflict_mcp":
			if decisions.ForMcp(a.Server) == ConflictSkip {
				return append(out, fmt.Sprintf("conflict skipped (mcp): %s", a.Server)), nil
			}
			entry := mcpByKey[a.Server]
			if entry == nil {
				return append(out, fmt.Sprintf("conflict mcp missing from inventory: %s", a.Server)), nil
			}
			return resolveMcpConflict(scope, cwd, entry, decisions.ForMcp(a.Server), decisions.Agents)
		case "skip_same", "skip_mcp_same":
			out = append(out, fmt.Sprintf("skip %s: %s", a.Path, a.Reason))
		case "ensure_canonical_copy":
			src := a.From
			if s, ok := skillSource[a.SkillKey]; ok {
				src = s
			}
			if err := replaceDirWithCopy(src, a.To, true); err != nil {
				return out, err
			}
			out = append(out, fmt.Sprintf("copied %s -> %s", src, a.To))
		case "symlink_skill":
			err := ForceSymlink(a.Link, a.Target, a.Agent, &out)
			return out, err
		case "unlink_skill":
			// Checked again here: the copy this relies on was made by an earlier step.
			entry := skillByKey[a.SkillKey]
			if entry == nil {
				return out, nil
			}
			canonSkill := filepath.Join(SkillOriginalDir(scope, cwd, skillIsRemote(entry.Origin)), a.SkillKey)
			if !shouldDropForeign(a.Path, canonSkill, canonSkill, false) {
				return append(out, "kept "+a.Path+": it is not an exact copy of "+canonSkill), nil
			}
			if user := neededBy(scope, cwd, a.Path); user != "" {
				return append(out, "kept "+a.Path+": "+user+" is reached through it"), nil
			}
			if err := RemovePath(a.Path); err != nil {
				return out, err
			}
			out = append(out, "unlinked "+a.Path)
		case "remove_mcp_hub":
			if err := removeMcpFromJSONHub(a.Hub, a.Server); err != nil {
				return out, err
			}
			out = append(out, fmt.Sprintf("hub remove %s from %s", a.Server, a.Hub))
		case "ensure_mcp_hub":
			norm := mcpSource[a.Server]
			if norm == nil {
				return append(out, fmt.Sprintf("no source mcp for %s", a.Server)), nil
			}
			// A hub entry that already says the same is the user's file: leave it.
			if hubHas(a.Hub, a.Server, norm) {
				return out, nil
			}
			if err := UpsertMcpJSONHub(a.Hub, a.Server, norm); err != nil {
				return out, err
			}
			out = append(out, fmt.Sprintf("hub upsert %s in %s", a.Server, a.Hub))
		case "write_mcp_server":
			norm := mcpSource[a.Server]
			if norm == nil {
				return out, nil
			}
			if err := WriteMcpToAgent(a.Path, agentByName(a.Agent), a.Server, norm); err != nil {
				return out, err
			}
			out = append(out, fmt.Sprintf("wrote mcp %s -> %s (%s)", a.Server, a.Path, a.Agent))
		}
		return out, nil
	}

	for _, a := range plan.Actions {
		if a.SkillKey != "" && failedSkills[a.SkillKey] {
			log = append(log, fmt.Sprintf("skipped %s for skill %s: an earlier step failed", a.Kind, a.SkillKey))
			continue
		}
		lines, err := apply(a)
		log = append(log, lines...)
		logx.Debug("sync action", "kind", a.Kind, "key", a.SkillKey+a.Server, "err", err)
		if err != nil {
			subject := a.SkillKey
			if subject == "" {
				subject = a.Server
			}
			if a.SkillKey != "" {
				failedSkills[a.SkillKey] = true
			}
			failures = append(failures, fmt.Errorf("%s %s: %w", a.Kind, subject, err))
		}
	}
	if len(failures) > 0 {
		return log, fmt.Errorf("%d of %d actions failed:\n%w", len(failures), len(plan.Actions), errors.Join(failures...))
	}
	return log, nil
}

func agentByName(name string) AgentKind {
	for _, a := range AllAgents() {
		if a.String() == name {
			return a
		}
	}
	return AgentCursor
}

func pickSkillWinner(entry *SkillEntry, policy ConflictPolicy, canonical string) *SkillPresence {
	source := preferSkill(entry.Presence, canonical, entry.Key)
	switch policy {
	case ConflictKeepSource:
		return source
	case ConflictKeepTarget:
		// First copy whose content differs from the source. A symlink to the
		// canonical copy has the same hash and would silently keep the source.
		for i := range entry.Presence {
			if h := entry.Presence[i].ContentHash; h != source.ContentHash && h != HashDangling {
				return &entry.Presence[i]
			}
		}
		return source
	}
	return nil
}

func pickMcpWinner(entry *McpEntry, policy ConflictPolicy, hub string) *McpPresence {
	source := preferMcp(entry.Presence, hub)
	switch policy {
	case ConflictKeepSource:
		return source
	case ConflictKeepTarget:
		for i := range entry.Presence {
			if entry.Presence[i].Fingerprint != source.Fingerprint {
				return &entry.Presence[i]
			}
		}
		return source
	}
	return nil
}

func resolveSkillConflict(scope Scope, cwd string, entry *SkillEntry, policy ConflictPolicy, agents []AgentKind) ([]string, error) {
	var log []string
	remote := skillIsRemote(entry.Origin)
	canonical := SkillOriginalDir(scope, cwd, remote)
	foreign := SkillOriginalDir(scope, cwd, !remote)
	if canonical == "" {
		return log, fmt.Errorf("no canonical skills dir")
	}
	winner := pickSkillWinner(entry, policy, canonical)
	winnerReal := winner.Path
	if winner.IsSymlink {
		if r, err := filepath.EvalSymlinks(winner.Path); err == nil {
			winnerReal = r
		}
	}
	canonSkill := filepath.Join(canonical, entry.Key)
	if err := os.MkdirAll(filepath.Dir(canonSkill), 0o755); err != nil {
		return log, err
	}
	if !sameFile(winnerReal, canonSkill) {
		if err := replaceDirWithCopy(winnerReal, canonSkill, true); err != nil {
			return log, err
		}
		log = append(log, fmt.Sprintf("conflict skill %s: keep %s → canonical %s", entry.Key, winner.Agent, canonSkill))
	} else {
		log = append(log, fmt.Sprintf("conflict skill %s: keep %s (already canonical)", entry.Key, winner.Agent))
	}
	// Replace the copies of this skill, under whatever folder name, and add the
	// link where an agent lacks it. A different skill that happens to sit at
	// <root>/<key> is not part of this conflict.
	targets := skillSyncTargets(scope, cwd, canonical, foreign, agents)
	for _, r := range targets {
		var links []string
		for _, p := range entry.Presence {
			if pathsEqual(filepath.Dir(p.Path), r.Path) {
				links = append(links, p.Path)
			}
		}
		for _, link := range links {
			if err := replaceWithSymlink(link, canonSkill, r.Agent.String(), &log); err != nil {
				return log, err
			}
		}
		// An agent that holds it only under another folder name lacks this one
		// too, and leaving it out would leave it for the next sync.
		if own := filepath.Join(r.Path, entry.Key); !slices.Contains(links, own) {
			if err := ForceSymlink(own, canonSkill, r.Agent.String(), &log); err != nil {
				return log, err
			}
		}
	}
	// Neither home may keep a different version under any folder name, or the
	// conflict returns. A link is just removed; a folder is backed up first. An
	// exact copy stays for the next sync to handle like any other.
	// The owning home goes first: its links into the other home are what would
	// keep an entry there.
	var homes []SkillPresence
	for _, home := range []string{canonical, foreign} {
		for _, p := range entry.Presence {
			if pathsEqual(filepath.Dir(p.Path), home) {
				homes = append(homes, p)
			}
		}
	}
	// An entry reached through another one is kept while that one stays, so
	// repeat until a pass removes nothing.
	for {
		var held []SkillPresence
		var kept []string
		removed := false
		for _, p := range homes {
			if pathsEqual(p.Path, canonSkill) ||
				sameTree(p.Path, canonSkill) || dependsOn(canonSkill, p.Path) {
				continue
			}
			if st, err := os.Lstat(p.Path); err != nil || (st.Mode()&os.ModeSymlink == 0 && sameFile(p.Path, canonSkill)) {
				continue
			}
			if user := neededBy(scope, cwd, p.Path); user != "" {
				held = append(held, p)
				kept = append(kept, "kept "+p.Path+": "+user+" is reached through it")
				continue
			}
			bak, err := backupTree(p.Path)
			if err != nil {
				return log, err
			}
			if err := RemovePath(p.Path); err != nil {
				return log, err
			}
			removed = true
			if bak != "" {
				log = append(log, "backup "+bak)
			}
			log = append(log, "removed "+p.Path)
		}
		if !removed || len(held) == 0 {
			log = append(log, kept...)
			break
		}
		homes = held
	}
	return log, nil
}

func resolveMcpConflict(scope Scope, cwd string, entry *McpEntry, policy ConflictPolicy, agents []AgentKind) ([]string, error) {
	var log []string
	installed := mcpIsInstalled(entry.SourceType)
	hub := McpOriginalPath(scope, cwd, installed)
	foreign := McpOriginalPath(scope, cwd, !installed)
	if hub == "" {
		return log, fmt.Errorf("no mcp hub")
	}
	winner := pickMcpWinner(entry, policy, hub)
	// The chosen definition replaces env and headers exactly. Merging the old
	// ones back would keep the conflict, and could send one server's
	// credentials to another. The previous files are backed up.
	if err := putMcp(hub, AgentAgents, entry.Key, winner.Normalized, false); err != nil {
		return log, err
	}
	log = append(log, fmt.Sprintf("conflict mcp %s: keep %s → hub %s", entry.Key, winner.Agent, hub))
	if findMcpAtPath(entry.Presence, foreign) != nil {
		if err := removeMcpFromJSONHub(foreign, entry.Key); err != nil {
			return log, err
		}
		log = append(log, fmt.Sprintf("hub remove %s from %s", entry.Key, foreign))
	}
	for _, r := range mcpSyncWriters(scope, cwd, hub, foreign, agents) {
		if err := putMcp(r.Path, r.Agent, entry.Key, winner.Normalized, false); err != nil {
			return log, err
		}
		log = append(log, fmt.Sprintf("conflict mcp %s: wrote %s (%s)", entry.Key, r.Path, r.Agent))
	}
	return log, nil
}

func RemovePath(path string) error {
	step()
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 || fi.Mode().IsRegular() {
		return os.Remove(path)
	}
	if fi.IsDir() {
		return os.RemoveAll(path)
	}
	return nil
}

// ForceSymlink links link to target. An entry already at link is replaced only
// when nothing would be lost; otherwise it is kept and reported in log.
func ForceSymlink(link, target, agent string, log *[]string) error {
	return placeSkillLink(link, target, agent, log, false)
}

// replaceWithSymlink is ForceSymlink for a conflict the user resolved: what is
// at link is backed up and replaced even though it differs.
func replaceWithSymlink(link, target, agent string, log *[]string) error {
	return placeSkillLink(link, target, agent, log, true)
}

func placeSkillLink(link, target, agent string, log *[]string, overwrite bool) error {
	if parent := filepath.Dir(link); parent != "" {
		if err := os.MkdirAll(parent, 0o755); err != nil {
			return err
		}
	}
	// Never replace the target with a link to itself. This happens when the link's
	// directory is an alias of the target's directory; removing the "old" link would
	// delete the real data and leave a self-referencing symlink.
	if physicalPath(link) == physicalPath(target) {
		*log = append(*log, fmt.Sprintf("skip symlink for %s: %s is the canonical path itself", agent, link))
		return nil
	}
	linkTarget := target
	if rel, ok := pathdiffRelative(link, target); ok {
		linkTarget = rel
	}
	// The old entry is moved aside, not deleted, until the new link exists.
	aside := ""
	if fi, err := os.Lstat(link); err == nil {
		if dependsOn(target, link) {
			*log = append(*log, fmt.Sprintf("skip symlink for %s: %s is how %s is reached", agent, link, target))
			return nil
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			dest, _ := linkDestination(link)
			if directLink(dest, target) {
				*log = append(*log, fmt.Sprintf("skip symlink for %s: %s already linked", agent, link))
				return nil
			}
			if !overwrite && !linkReplaceable(link, target, target) {
				*log = append(*log, fmt.Sprintf("kept %s for %s: it links to something different (%s)", link, agent, dest))
				return nil
			}
		} else {
			// The target lives in this very entry: it is the only copy.
			if sameFile(link, target) || within(target, link) {
				*log = append(*log, fmt.Sprintf("skip symlink for %s: %s holds the content of %s", agent, link, target))
				return nil
			}
			if !redundantDir(link, target) {
				if !overwrite {
					*log = append(*log, fmt.Sprintf("kept %s for %s: it differs from %s", link, agent, target))
					return nil
				}
				bak, err := backupTree(link)
				if err != nil {
					return err
				}
				*log = append(*log, "backup "+bak)
			}
		}
		aside = fmt.Sprintf("%s.synca-old-%d-%d", link, os.Getpid(), time.Now().UnixNano())
		step()
		if err := os.Rename(link, aside); err != nil {
			return err
		}
	}
	step()
	if err := os.Symlink(linkTarget, link); err != nil {
		if aside != "" {
			_ = os.Rename(aside, link)
		}
		return err
	}
	if aside != "" {
		if err := RemovePath(aside); err != nil {
			*log = append(*log, fmt.Sprintf("warning: could not remove %s: %v", aside, err))
		}
	}
	*log = append(*log, fmt.Sprintf("symlink %s -> %s (%s)", link, linkTarget, agent))
	return nil
}

func pathdiffRelative(link, target string) (string, bool) {
	linkParent := filepath.Dir(link)
	// Only the parent is resolved: a store entry that is itself a link stays
	// the thing agents point at.
	targetC := physicalPath(target)
	linkC, err := filepath.EvalSymlinks(linkParent)
	if err != nil {
		linkC = linkParent
	}
	return pathdiff(linkC, targetC), true
}

func pathdiff(fromDir, to string) string {
	from := splitComps(fromDir)
	toc := splitComps(to)
	i := 0
	for i < len(from) && i < len(toc) && from[i] == toc[i] {
		i++
	}
	var rel []string
	for range from[i:] {
		rel = append(rel, "..")
	}
	rel = append(rel, toc[i:]...)
	if len(rel) == 0 {
		return "."
	}
	return filepath.Join(rel...)
}

func splitComps(p string) []string {
	vol := filepath.VolumeName(p)
	p = strings.TrimPrefix(p, vol)
	return strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' })
}

// CopyDirRecursive copies regular files, directories and the relative symlinks
// that stay inside the tree; other links are left out. Any walk or IO error is returned; a partial copy
// is never reported as success.
func CopyDirRecursive(src, dst string) error { return copyTree(src, dst, false) }

// copyTree copies src to dst. allLinks also keeps links that leave the tree,
// which is right for a skill already on this machine and wrong for a
// downloaded one.
func copyTree(src, dst string, allLinks bool) error {
	if r, err := filepath.EvalSymlinks(src); err == nil {
		src = r
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	return filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		dest := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(dest, 0o755)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			// A downloaded link must stay inside on disk, not only as text.
			if inTreeLink(src, p, target) && (allLinks || !stepsThroughLink(p, target)) {
				return os.Symlink(target, dest)
			}
			// Written absolute, so it means the same from the new directory.
			if allLinks {
				return os.Symlink(linkTo(p, target), dest)
			}
			return nil
		}
		if info.Mode().IsRegular() {
			if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
				return err
			}
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			perm := info.Mode().Perm()
			step()
			return os.WriteFile(dest, data, perm)
		}
		return nil
	})
}

// replaceDirWithCopy copies src into a staging directory beside dst, then swaps
// it in. If the copy fails, dst is untouched. A dst whose content differs is
// backed up before the swap.
func replaceDirWithCopy(src, dst string, allLinks bool) error {
	parent := filepath.Dir(dst)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(parent, ".synca-stage-*")
	if err != nil {
		return err
	}
	if err := os.Chmod(stage, 0o755); err != nil {
		_ = os.RemoveAll(stage)
		return err
	}
	if err := copyTree(src, stage, allLinks); err != nil {
		_ = os.RemoveAll(stage)
		return err
	}
	aside := ""
	if st, err := os.Lstat(dst); err == nil {
		if st.Mode()&os.ModeSymlink == 0 {
			if st.IsDir() && sameTree(dst, stage) {
				return os.RemoveAll(stage)
			}
			if _, err := backupTree(dst); err != nil {
				_ = os.RemoveAll(stage)
				return err
			}
		}
		aside = stage + ".old"
		step()
		if err := os.Rename(dst, aside); err != nil {
			_ = os.RemoveAll(stage)
			return err
		}
	}
	step()
	if err := os.Rename(stage, dst); err != nil {
		if aside != "" {
			_ = os.Rename(aside, dst)
		}
		_ = os.RemoveAll(stage)
		return err
	}
	if aside != "" {
		_ = RemovePath(aside)
	}
	return nil
}

// ---------- MCP writers ----------

func UpsertMcpJSONHub(hub, server string, norm *McpNormalized) error {
	return putMcp(hub, AgentAgents, server, norm, true)
}

// hubHas reports whether the hub already defines server the same way.
func hubHas(hub, server string, norm *McpNormalized) bool {
	servers, err := readMcpServersJSON(hub)
	if err != nil {
		return false
	}
	for name, cur := range servers {
		if NormalizeKey(name) == NormalizeKey(server) && McpFingerprint(&cur) == McpFingerprint(norm) {
			return true
		}
	}
	return false
}

// entryName is the name the file already uses for this server, so a config that
// says "My_Server" is updated instead of gaining a second "my-server".
func entryName(servers map[string]any, server string) string {
	if _, ok := servers[server]; ok {
		return server
	}
	for _, name := range sortedKeys(servers) {
		if NormalizeKey(name) == NormalizeKey(server) {
			return name
		}
	}
	return server
}

// mcpOwnedKeys are the settings synca translates between agents. Every other
// key on an entry belongs to the user or the agent and is carried over.
var mcpOwnedKeys = map[string]bool{
	"type": true, "transport": true, "command": true, "args": true,
	"url": true, "serverUrl": true, "httpUrl": true,
	"enabled": true, "disabled": true,
	"env": true, "environment": true, "headers": true,
}

// keepForeignKeys keeps foreign keys of the old entry, and its on/off setting when
// the new definition does not say.
func keepForeignKeys(obj map[string]any, old any, norm *McpNormalized) {
	m, ok := old.(map[string]any)
	if !ok {
		return
	}
	for k, v := range m {
		if !mcpOwnedKeys[k] || (norm.Enabled == nil && (k == "enabled" || k == "disabled")) {
			obj[k] = v
		}
	}
}

// putMcp writes one server into one config. With merge, env and header keys
// only the old entry has are kept.
func putMcp(path string, agent AgentKind, server string, norm *McpNormalized, merge bool) error {
	if parent := filepath.Dir(path); parent != "" {
		if err := os.MkdirAll(parent, 0o755); err != nil {
			return err
		}
	}
	write := writeMcpServersJSON
	switch agent {
	case AgentGrok:
		write = writeGrokToml
	case AgentOpenCode:
		write = writeOpencode
	case AgentAgents: // a hub, not an agent's config
		return write(path, server, norm, merge)
	}
	name, before := mcpEntryHashAt(path, agent, server)
	if err := dropStaleMcpRecord(path, name, before); err != nil {
		return err
	}
	if err := write(path, server, norm, merge); err != nil {
		return err
	}
	noteMcpWrite(path, agent, server, before)
	return nil
}

// mergeEnv preserves existing env secrets into obj when source lacks them.
func mergeEnv(obj map[string]any, existing any) {
	old, ok := existing.(map[string]any)
	if !ok {
		return
	}
	oldEnv, ok := old["env"].(map[string]any)
	if !ok {
		return
	}
	// Source env may arrive as map[string]string (from McpNormalized) or map[string]any
	// (read back from JSON); accept both so source values are never dropped.
	env := map[string]any{}
	switch cur := obj["env"].(type) {
	case map[string]string:
		for k, v := range cur {
			env[k] = v
		}
	case map[string]any:
		for k, v := range cur {
			env[k] = v
		}
	}
	for k, v := range oldEnv {
		if _, present := env[k]; !present {
			env[k] = v
		}
	}
	if len(env) > 0 {
		obj["env"] = env
	}
}

// mergeHeaders preserves header values already in a config, so a sync that
// only knows header names from another agent never drops a secret. The caller
// has checked that both entries are the same server.
func mergeHeaders(obj map[string]any, existing any) {
	old, ok := existing.(map[string]any)
	if !ok {
		return
	}
	oldHeaders, ok := old["headers"].(map[string]any)
	if !ok {
		return
	}
	headers := map[string]any{}
	switch cur := obj["headers"].(type) {
	case map[string]string:
		for k, v := range cur {
			headers[k] = v
		}
	case map[string]any:
		for k, v := range cur {
			headers[k] = v
		}
	}
	for k, v := range oldHeaders {
		if _, present := headers[k]; !present {
			headers[k] = v
		}
	}
	if len(headers) > 0 {
		obj["headers"] = headers
	}
}

func WriteMcpToAgent(path string, agent AgentKind, server string, norm *McpNormalized) error {
	return putMcp(path, agent, server, norm, true)
}

func NormalizedToJSON(norm *McpNormalized) map[string]any {
	obj := map[string]any{}
	obj["type"] = norm.Transport
	if norm.Command != nil && len(norm.Command) > 0 {
		obj["command"] = norm.Command[0]
		args := append([]string{}, norm.Command[1:]...)
		if norm.Args != nil {
			args = append(args, norm.Args...)
		}
		if len(args) > 0 {
			obj["args"] = args
		}
	} else if norm.Args != nil {
		obj["args"] = norm.Args
	}
	if norm.URL != nil {
		obj["url"] = *norm.URL
	}
	if norm.Enabled != nil {
		obj["enabled"] = *norm.Enabled
	}
	if len(norm.Env) > 0 {
		obj["env"] = norm.Env
	}
	if len(norm.Headers) > 0 {
		obj["headers"] = norm.Headers
	}
	return obj
}

// readJSONObject reads a JSON object file. A missing or empty file is an empty
// object. Any other failure is returned, so a caller never overwrites a config
// it could not parse.
func readJSONObject(path string) (map[string]any, fileText, error) {
	was, err := readText(path)
	if err != nil {
		return nil, was, err
	}
	text := was.data
	if strings.TrimSpace(string(text)) == "" {
		return map[string]any{}, was, nil
	}
	// Numbers stay as written: float64 would round large integers on rewrite.
	var root map[string]any
	dec := json.NewDecoder(strings.NewReader(string(text)))
	dec.UseNumber()
	if err := json.Unmarshal(text, new(any)); err != nil {
		return nil, was, fmt.Errorf("%s is not valid JSON (comments are not supported); fix it or move it aside: %w", path, err)
	}
	if err := dec.Decode(&root); err != nil {
		return nil, was, fmt.Errorf("%s is not a JSON object; fix it or move it aside: %w", path, err)
	}
	if root == nil {
		root = map[string]any{}
	}
	return root, was, nil
}

// objectMember returns root[key] as an object, creating it when absent. A
// member of another type is an error, not something to replace.
func objectMember(root map[string]any, key, path string) (map[string]any, error) {
	v, present := root[key]
	if !present || v == nil {
		m := map[string]any{}
		root[key] = m
		return m, nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s: %q is not an object", path, key)
	}
	return m, nil
}

func writeJSONPretty(path string, was fileText, v any) error {
	var buf strings.Builder
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return err
	}
	return writeConfigFile(path, was, []byte(strings.TrimSuffix(buf.String(), "\n")))
}

// ownWrites is what this process last wrote to each config. One run writes a
// config once per server, and backing up synca's own half-finished versions
// would push the file the person had out of the backup list.
var ownWrites sync.Map // real path -> string

// writeConfigFile replaces an agent or hub config: unchanged content is left
// alone, content synca did not write itself is backed up, and a new file is
// private because server definitions often carry credentials. was is the content
// data was computed from; a file saved by another program since is left alone.
func writeConfigFile(path string, was fileText, data []byte) error {
	if err := was.unchanged(path); err != nil {
		return err
	}
	if was.exists {
		if string(was.data) == string(data) {
			return nil
		}
		if last, ok := ownWrites.Load(physicalPath(path)); !ok || last != string(was.data) {
			if _, err := backupHookFile(path); err != nil {
				return fmt.Errorf("back up %s: %w", path, err)
			}
		}
	}
	if err := atomicReplace(path, data, 0o600, func() error { return was.unchanged(path) }); err != nil {
		return err
	}
	ownWrites.Store(physicalPath(path), string(data))
	return nil
}

func writeMcpServersJSON(path, server string, norm *McpNormalized, merge bool) error {
	root, was, err := readJSONObject(path)
	if err != nil {
		return err
	}
	servers, err := objectMember(root, "mcpServers", path)
	if err != nil {
		return err
	}
	name := entryName(servers, server)
	obj := NormalizedToJSON(norm)
	keepForeignKeys(obj, servers[name], norm)
	if old, ok := servers[name].(map[string]any); ok && merge && sameMcpServer(norm, jsonToNormalized(old)) {
		mergeEnv(obj, servers[name])
		mergeHeaders(obj, servers[name])
	}
	dropUnset(obj, norm)
	servers[name] = obj
	return writeJSONPretty(path, was, root)
}

func opencodeEntry(norm *McpNormalized) map[string]any {
	obj := map[string]any{}
	if norm.Transport == "stdio" {
		obj["type"] = "local"
		var cmd []string
		if norm.Command != nil {
			cmd = append(cmd, norm.Command...)
		}
		if norm.Args != nil {
			cmd = append(cmd, norm.Args...)
		}
		obj["command"] = cmd
	} else {
		obj["type"] = "remote"
		if norm.URL != nil {
			obj["url"] = *norm.URL
		}
	}
	if norm.Enabled != nil {
		obj["enabled"] = *norm.Enabled
	}
	if len(norm.Env) > 0 {
		obj["environment"] = norm.Env
	}
	if len(norm.Headers) > 0 {
		obj["headers"] = norm.Headers
	}
	return obj
}

func writeOpencode(path, server string, norm *McpNormalized, merge bool) error {
	root, was, err := readJSONObject(path)
	if err != nil {
		return err
	}
	mcp, err := objectMember(root, "mcp", path)
	if err != nil {
		return err
	}
	name := entryName(mcp, server)
	obj := opencodeEntry(norm)
	keepForeignKeys(obj, mcp[name], norm)
	// preserve env (either key spelling) and headers from the existing entry
	if old, ok := mcp[name].(map[string]any); ok && merge && sameMcpServer(norm, jsonToNormalized(old)) {
		var oldEnv map[string]any
		if e, ok := old["environment"].(map[string]any); ok {
			oldEnv = e
		} else if e, ok := old["env"].(map[string]any); ok {
			oldEnv = e
		}
		if oldEnv != nil {
			env := map[string]any{}
			if cur, ok := obj["environment"].(map[string]string); ok {
				for k, v := range cur {
					env[k] = v
				}
			}
			for k, v := range oldEnv {
				if _, present := env[k]; !present {
					env[k] = v
				}
			}
			if len(env) > 0 {
				obj["environment"] = env
			}
		}
		mergeHeaders(obj, old)
	}
	dropUnset(obj, norm)
	mcp[name] = obj
	return writeJSONPretty(path, was, root)
}

func writeGrokToml(path, server string, norm *McpNormalized, merge bool) error {
	root := map[string]any{}
	was, err := readText(path)
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(was.data)) != "" {
		if _, err := toml.Decode(string(was.data), &root); err != nil {
			return fmt.Errorf("%s is not valid TOML; fix it or move it aside: %w", path, err)
		}
	}
	servers, err := objectMember(root, "mcp_servers", path)
	if err != nil {
		return err
	}

	name := entryName(servers, server)
	tbl := map[string]any{"type": norm.Transport}
	if len(norm.Command) > 0 {
		tbl["command"] = norm.Command[0]
		args := append([]string{}, norm.Command[1:]...)
		if norm.Args != nil {
			args = append(args, norm.Args...)
		}
		if len(args) > 0 {
			tbl["args"] = args
		}
	} else if norm.Args != nil {
		tbl["args"] = norm.Args
	}
	if norm.URL != nil {
		tbl["url"] = *norm.URL
	}
	if norm.Enabled != nil {
		tbl["enabled"] = *norm.Enabled
	}
	keepForeignKeys(tbl, servers[name], norm)
	old, _ := servers[name].(map[string]any)
	// The new values win; merge only keeps keys the new definition lacks.
	for key, values := range map[string]map[string]string{"env": norm.Env, "headers": norm.Headers} {
		out := map[string]any{}
		if prev, ok := old[key].(map[string]any); ok && merge && sameMcpServer(norm, tomlToNormalized(old)) {
			for k, v := range prev {
				out[k] = v
			}
		}
		for k, v := range values {
			out[k] = v
		}
		if len(out) > 0 {
			tbl[key] = out
		}
	}
	dropUnset(tbl, norm)
	servers[name] = tbl

	var sb strings.Builder
	if err := toml.NewEncoder(&sb).Encode(root); err != nil {
		return err
	}
	return writeConfigFile(path, was, []byte(sb.String()))
}

func MergePlans(a, b *SyncPlan) *SyncPlan {
	if a.Scope != b.Scope {
		return a
	}
	a.Actions = append(a.Actions, b.Actions...)
	a.DryRun = a.DryRun && b.DryRun
	return a
}
