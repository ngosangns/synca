package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

// ManageAction — same serde shape: {"kind":...,variant fields}.
type ManageAction struct {
	Kind     string `json:"kind"`
	From     string `json:"from,omitempty"`
	To       string `json:"to,omitempty"`
	Link     string `json:"link,omitempty"`
	Target   string `json:"target,omitempty"`
	SkillKey string `json:"skill_key,omitempty"`
	Agent    string `json:"agent,omitempty"`
	Path     string `json:"path,omitempty"`
	Hub      string `json:"hub,omitempty"`
	Server   string `json:"server,omitempty"`
	Source   string `json:"source,omitempty"`
	// Origin is the lock entry a record_origin action writes. It is not part of
	// the JSON plan.
	Origin *LockEntry `json:"-"`
	// Mcp is a per-action payload so a multi-server plan can carry a different
	// config per action; when nil, the plan-wide mcpPayload is used.
	Mcp *McpNormalized `json:"-"`
	// McpOrigin is the lock entry a record_mcp_origin action writes.
	McpOrigin *McpLockEntry `json:"-"`
	// seen is what a removal found at Path (for an MCP server: its entry in the
	// config) when it was planned, and copies are the folders of which one must
	// hold the same skill for it to go.
	seen   string
	copies []string
}

// MarshalJSON matches the serde enum field order per variant.
func (a ManageAction) MarshalJSON() ([]byte, error) {
	type j struct {
		Kind     string `json:"kind"`
		From     string `json:"from,omitempty"`
		To       string `json:"to,omitempty"`
		Link     string `json:"link,omitempty"`
		Target   string `json:"target,omitempty"`
		Path     string `json:"path,omitempty"`
		SkillKey string `json:"skill_key,omitempty"`
		Agent    string `json:"agent,omitempty"`
		Hub      string `json:"hub,omitempty"`
		Server   string `json:"server,omitempty"`
		Source   string `json:"source,omitempty"`
	}
	switch a.Kind {
	case "unlink_skill":
		return json.Marshal(struct {
			Kind     string `json:"kind"`
			Path     string `json:"path"`
			SkillKey string `json:"skill_key"`
			Agent    string `json:"agent"`
		}{a.Kind, a.Path, a.SkillKey, a.Agent})
	case "purge_canonical_skill":
		return json.Marshal(struct {
			Kind     string `json:"kind"`
			Path     string `json:"path"`
			SkillKey string `json:"skill_key"`
		}{a.Kind, a.Path, a.SkillKey})
	case "write_mcp_agent", "remove_mcp_agent":
		return json.Marshal(struct {
			Kind   string `json:"kind"`
			Path   string `json:"path"`
			Agent  string `json:"agent"`
			Server string `json:"server"`
		}{a.Kind, a.Path, a.Agent, a.Server})
	default:
		return json.Marshal(j{
			Kind: a.Kind, From: a.From, To: a.To, Link: a.Link, Target: a.Target,
			Path: a.Path, SkillKey: a.SkillKey, Agent: a.Agent, Hub: a.Hub, Server: a.Server, Source: a.Source,
		})
	}
}

type ManagePlan struct {
	Scope   string         `json:"scope"`
	DryRun  bool           `json:"dry_run"`
	Actions []ManageAction `json:"actions"`
	Notes   []string       `json:"notes"`
	// Failed names the servers mcp update could not update.
	Failed []string `json:"-"`
}

func skillKeyFromDir(dir string) string {
	var name string
	if n, ok := skillFrontmatterName(filepath.Join(dir, "SKILL.md")); ok {
		name = n
	} else {
		name = SkillDisplayName(dir)
	}
	if name == "" {
		name = filepath.Base(dir)
	}
	return NormalizeKey(name)
}

// PlanInstallSkill plans a copy of sourceDir into the canonical directory and
// links to agents. A non-nil origin records where the skill came from. A nil
// origin on a skill the lock file lists as remote removes that record, since
// the installed copy is now a local one.
func PlanInstallSkill(scope Scope, cwd, sourceDir string, agentsFilter []AgentKind, origin *LockEntry) (*ManagePlan, error) {
	remote := origin != nil && origin.Remote()
	canonical := SkillOriginalDir(scope, cwd, remote)
	if canonical == "" {
		return nil, fmt.Errorf("no project root for project scope")
	}
	key := skillKeyFromDir(sourceDir)
	if !safeName(key) {
		return nil, fmt.Errorf("invalid skill name %q in %s: it must be a single folder name", key, sourceDir)
	}
	canonSkill := filepath.Join(canonical, key)
	foreign := SkillOriginalDir(scope, cwd, !remote)
	plan := &ManagePlan{
		Scope:  scope.String(),
		DryRun: true,
		Notes:  []string{fmt.Sprintf("install skill '%s' from %s", key, sourceDir)},
	}
	plan.Actions = append(plan.Actions, ManageAction{
		Kind: "copy_skill", From: sourceDir, To: canonSkill, SkillKey: key,
	})
	readers := hubReaders()
	hub := InstalledSkillsDir(scope, cwd)
	for _, r := range SkillRoots(scope, cwd) {
		if pathsEqual(r.Path, canonical) || pathsEqual(r.Path, foreign) {
			continue
		}
		// A hub reader loads an installed skill through .agents/skills already;
		// a link in its own directory would load it twice.
		if readers[r.Agent] && pathsEqual(canonical, hub) {
			continue
		}
		if agentsFilter != nil && !agentIn(r.Agent, agentsFilter) {
			continue
		}
		if rootAliasesCanonical(r.Path, canonical) {
			continue
		}
		link := filepath.Join(r.Path, key)
		if st, err := os.Lstat(link); err == nil {
			keep := false
			if st.Mode()&os.ModeSymlink != 0 {
				keep = !linkReplaceable(link, canonSkill, sourceDir)
			} else if !sameFile(link, sourceDir) {
				keep = !redundantDir(link, sourceDir)
			}
			if keep {
				plan.Notes = append(plan.Notes, fmt.Sprintf("kept: %s differs and is not overwritten (sync shows it as a conflict)", link))
				continue
			}
		}
		plan.Actions = append(plan.Actions, ManageAction{
			Kind: "symlink_skill", Link: filepath.Join(r.Path, key), Target: canonSkill,
			SkillKey: key, Agent: r.Agent.String(),
		})
	}
	if lock := LockPath(scope, cwd); lock != "" {
		if origin != nil {
			entry := *origin
			if filepath.Base(lock) == projectLockName {
				hash, err := ComputeFolderHash(sourceDir, projectLockVersion(lock))
				if err != nil {
					return nil, err
				}
				entry.ComputedHash = hash
				entry.FolderHash = ""
				// The project's lock file is committed; Git asks its credential
				// helper for the login instead.
				entry.SourceURL = withoutLogin(entry.SourceURL)
			}
			plan.Actions = append(plan.Actions, ManageAction{
				Kind: "record_origin", Path: lock, SkillKey: key, Source: entry.Source, Origin: &entry,
			})
		} else if _, ok := ReadLock(scope, cwd)[key]; ok {
			plan.Actions = append(plan.Actions, ManageAction{
				Kind: "forget_origin", Path: lock, SkillKey: key,
			})
		}
	}
	return plan, nil
}

func presenceAgentIn(name string, filter []AgentKind) bool {
	for _, a := range filter {
		if a.String() == name {
			return true
		}
	}
	return false
}

func PlanRemoveSkill(scope Scope, cwd, key string, agentsFilter []AgentKind, purge bool) (*ManagePlan, error) {
	requested := key
	key = NormalizeKey(key)
	remote := false
	if e, ok := ReadLock(scope, cwd)[key]; ok {
		remote = e.Remote()
	}
	canonical := SkillOriginalDir(scope, cwd, remote)
	if canonical == "" {
		return nil, fmt.Errorf("no project root for project scope")
	}
	note := fmt.Sprintf("unlink skill '%s' from agents (canonical kept)", key)
	if purge {
		note = fmt.Sprintf("PURGE skill '%s' (canonical + all agent links)", key)
	}
	plan := &ManagePlan{Scope: scope.String(), DryRun: true, Notes: []string{note}}
	// Skill keys come from SKILL.md frontmatter, so the folder name can differ
	// from the key (folder "gitbutler", name "but"). Act on the paths the scan
	// actually found for this key instead of guessing <root>/<key>.
	found := false
	localHome := LocalSkillsDir(scope, cwd)
	installedHome := InstalledSkillsDir(scope, cwd)
	for _, e := range ScanSkills(scope, cwd) {
		if e.Key != key {
			continue
		}
		found = true
		for _, p := range e.Presence {
			parent := filepath.Dir(p.Path)
			if pathsEqual(parent, localHome) || pathsEqual(parent, installedHome) {
				if purge {
					plan.Actions = append(plan.Actions, ManageAction{
						Kind: "purge_canonical_skill", Path: p.Path, SkillKey: key, seen: entryState(p.Path),
					})
				}
				continue
			}
			if agentsFilter != nil && !presenceAgentIn(p.Agent, agentsFilter) {
				continue
			}
			// This agent reads the canonical dir through a symlinked root, so the path
			// is the canonical copy itself; unlinking it would delete the skill.
			if rootAliasesCanonical(filepath.Dir(p.Path), canonical) {
				continue
			}
			// Without --purge only links and exact copies of a home go: a folder
			// with its own content may be the only one there is.
			var copies []string
			if !purge && !p.IsSymlink {
				copies = []string{filepath.Join(localHome, key), filepath.Join(installedHome, key)}
			}
			if copies != nil && !hasCopy(p.Path, copies) {
				plan.Notes = append(plan.Notes, fmt.Sprintf("kept: %s has content of its own (--purge deletes it)", p.Path))
				continue
			}
			plan.Actions = append(plan.Actions, ManageAction{
				Kind: "unlink_skill", Path: p.Path, SkillKey: key, Agent: p.Agent,
				seen: entryState(p.Path), copies: copies,
			})
		}
	}
	if !found {
		return nil, fmt.Errorf("no skill named %s", requested)
	}
	if purge {
		if lock := LockPath(scope, cwd); lock != "" {
			if _, ok := ReadLock(scope, cwd)[key]; ok {
				plan.Actions = append(plan.Actions, ManageAction{
					Kind: "forget_origin", Path: lock, SkillKey: key,
				})
			}
		}
	}
	if len(plan.Actions) == 0 {
		plan.Notes = append(plan.Notes, fmt.Sprintf("nothing to remove for skill '%s'", key))
	}
	return plan, nil
}

func PlanAddMcp(scope Scope, cwd, name string, norm *McpNormalized, agentsFilter []AgentKind) (*ManagePlan, error) {
	return planAddMcp(scope, cwd, name, norm, agentsFilter, false)
}

func planAddMcp(scope Scope, cwd, name string, norm *McpNormalized, agentsFilter []AgentKind, installed bool) (*ManagePlan, error) {
	key := NormalizeKey(name)
	hub := McpOriginalPath(scope, cwd, installed)
	foreign := McpOriginalPath(scope, cwd, !installed)
	if hub == "" {
		return nil, fmt.Errorf("no project root for project scope")
	}
	plan := &ManagePlan{
		Scope:  scope.String(),
		DryRun: true,
		Notes:  []string{fmt.Sprintf("add mcp '%s' to hub + agents", key)},
	}
	plan.Actions = append(plan.Actions, ManageAction{
		Kind: "upsert_mcp_hub", Hub: hub, Server: key,
	})
	for _, r := range McpConfigPaths(scope, cwd) {
		if pathsEqual(r.Path, hub) || pathsEqual(r.Path, foreign) {
			continue
		}
		if agentsFilter != nil && !agentIn(r.Agent, agentsFilter) {
			continue
		}
		plan.Actions = append(plan.Actions, ManageAction{
			Kind: "write_mcp_agent", Path: r.Path, Agent: r.Agent.String(), Server: key,
		})
	}
	if norm != nil {
		// Notes are printed: names only. The values are written on apply.
		kept := keepStoredValues(plan, norm, scope, cwd)
		note := func(field string, names []string) {
			for _, name := range names {
				if wasKept(kept, field, name) {
					plan.Notes = append(plan.Notes, fmt.Sprintf("%s %s: stored value kept", field, name))
				} else {
					plan.Notes = append(plan.Notes, fmt.Sprintf("%s %s=%s", field, name, SecretMask))
				}
			}
		}
		headerKeys := headerKeysOf(norm)
		sort.Strings(headerKeys)
		note("env", norm.EnvKeys)
		note("header", headerKeys)
		for _, name := range norm.UnsetEnv {
			plan.Notes = append(plan.Notes, fmt.Sprintf("env %s: removed", name))
		}
		for _, name := range norm.UnsetHeaders {
			plan.Notes = append(plan.Notes, fmt.Sprintf("header %s: removed", name))
		}
		noteDroppedCredentials(plan, norm, addAgain(scope))
	}
	return plan, nil
}

func PlanRemoveMcp(scope Scope, cwd, name string, agentsFilter []AgentKind, keepHub bool) (*ManagePlan, error) {
	key := NormalizeKey(name)
	if InstalledMcpPath(scope, cwd) == "" {
		return nil, fmt.Errorf("no project root for project scope")
	}
	if keepHub && len(agentsFilter) == 0 {
		return nil, fmt.Errorf("--keep-hub requires --agents")
	}
	note := fmt.Sprintf("remove mcp '%s' from hub + agents", key)
	if keepHub {
		note = fmt.Sprintf("remove mcp '%s' from agents (hub kept)", key)
	}
	plan := &ManagePlan{
		Scope:  scope.String(),
		DryRun: true,
		Notes:  []string{note},
	}
	found := false
	for _, e := range ScanMcp(scope, cwd) {
		if e.Key != key {
			continue
		}
		found = true
		for _, p := range e.Presence {
			// The hub is removed whenever the server is in it, including when
			// --agents limits which agent configs are edited. --keep-hub keeps
			// the hub so the next sync can restore the agent links.
			if pathsEqual(p.Path, LocalMcpPath(scope, cwd)) || pathsEqual(p.Path, InstalledMcpPath(scope, cwd)) {
				if !keepHub {
					plan.Actions = append(plan.Actions, ManageAction{
						Kind: "remove_mcp_hub", Hub: p.Path, Server: key,
						seen: mcpEntryState(p.Path, "", key),
					})
				}
				continue
			}
			if agentsFilter != nil && !presenceAgentIn(p.Agent, agentsFilter) {
				continue
			}
			plan.Actions = append(plan.Actions, ManageAction{
				Kind: "remove_mcp_agent", Path: p.Path, Agent: p.Agent, Server: key,
				seen: mcpEntryState(p.Path, p.Agent, key),
			})
		}
	}
	if !found {
		return nil, fmt.Errorf("no MCP server named %s", name)
	}
	if !keepHub {
		if lock := McpLockPath(scope, cwd); lock != "" {
			if _, err := readMcpLock(lock); err == nil {
				plan.Actions = append(plan.Actions, ManageAction{
					Kind:   "forget_mcp_origin",
					Path:   lock,
					Server: key,
				})
			}
		}
	}
	if len(plan.Actions) == 0 {
		plan.Notes = append(plan.Notes, fmt.Sprintf("nothing to remove for mcp '%s'", key))
	}
	return plan, nil
}

// ApplyManagePlan runs every action. A failed action is logged and the rest
// still run, except that a skill whose copy failed gets no link. All failures
// are returned together with the log.
func ApplyManagePlan(plan *ManagePlan, mcpPayload *McpNormalized) ([]string, error) {
	unlock, err := lockWrites()
	if err != nil {
		return nil, err
	}
	defer unlock()
	var log []string
	var failures []error
	failedSkills := map[string]bool{}
	keptServers := map[string]bool{}
	for _, a := range plan.Actions {
		if a.Kind == "forget_mcp_origin" && keptServers[a.Server] {
			log = append(log, fmt.Sprintf("kept the origin of mcp %s: an earlier step failed", a.Server))
			continue
		}
		if a.SkillKey != "" && failedSkills[a.SkillKey] && (a.Kind == "symlink_skill" || a.Kind == "record_origin" || a.Kind == "forget_origin") {
			log = append(log, fmt.Sprintf("skipped %s for skill %s: an earlier step failed", a.Kind, a.SkillKey))
			continue
		}
		lines, err := applyManageAction(a, mcpPayload)
		log = append(log, lines...)
		if err != nil {
			subject := a.SkillKey
			if subject == "" {
				subject = a.Server
			}
			if a.Kind == "remove_mcp_hub" || a.Kind == "remove_mcp_agent" {
				keptServers[a.Server] = true
			}
			if a.Kind == "copy_skill" || a.Kind == "purge_canonical_skill" {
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

// stillRemovable fails when what a removal deletes is no longer what was
// planned: the plan is made before the write lock, and nothing is backed up.
func stillRemovable(a ManageAction) error {
	if entryState(a.Path) != a.seen {
		return fmt.Errorf("kept %s: it changed after the plan was made, run again", a.Path)
	}
	if a.copies != nil && !hasCopy(a.Path, a.copies) {
		return fmt.Errorf("kept %s: no other copy of it is left", a.Path)
	}
	return nil
}

func hasCopy(dir string, copies []string) bool {
	for _, c := range copies {
		if redundantDir(dir, c) {
			return true
		}
	}
	return false
}

func applyManageAction(a ManageAction, mcpPayload *McpNormalized) ([]string, error) {
	var log []string
	switch a.Kind {
	case "copy_skill":
		if err := replaceDirWithCopy(a.From, a.To, false); err != nil {
			return log, err
		}
		log = append(log, fmt.Sprintf("copied skill %s: %s -> %s", a.SkillKey, a.From, a.To))
	case "symlink_skill":
		err := ForceSymlink(a.Link, a.Target, a.Agent, &log)
		return log, err
	case "unlink_skill":
		if _, err := os.Lstat(a.Path); err == nil {
			if err := stillRemovable(a); err != nil {
				return log, err
			}
			if err := RemovePath(a.Path); err != nil {
				return log, err
			}
			log = append(log, fmt.Sprintf("unlinked skill %s from %s: %s", a.SkillKey, a.Agent, a.Path))
		}
	case "purge_canonical_skill":
		if _, err := os.Lstat(a.Path); err == nil {
			if err := stillRemovable(a); err != nil {
				return log, err
			}
			if err := RemovePath(a.Path); err != nil {
				return log, err
			}
			log = append(log, fmt.Sprintf("purged canonical skill %s: %s", a.SkillKey, a.Path))
		}
	case "record_origin":
		if a.Origin == nil {
			return log, fmt.Errorf("origin required for record_origin")
		}
		if err := RecordOrigin(a.Path, a.SkillKey, *a.Origin); err != nil {
			return log, err
		}
		log = append(log, fmt.Sprintf("recorded origin of %s: %s", a.SkillKey, a.Source))
	case "forget_origin":
		removed, err := ForgetOrigin(a.Path, a.SkillKey)
		if err != nil {
			return log, err
		}
		if removed {
			log = append(log, fmt.Sprintf("forgot origin of %s", a.SkillKey))
		}
	case "upsert_mcp_hub":
		payload := a.Mcp
		if payload == nil {
			payload = mcpPayload
		}
		if payload == nil {
			return log, fmt.Errorf("mcp payload required for UpsertMcpHub")
		}
		if err := UpsertMcpJSONHub(a.Hub, a.Server, payload); err != nil {
			return log, err
		}
		log = append(log, fmt.Sprintf("hub upsert %s in %s", a.Server, a.Hub))
	case "write_mcp_agent":
		payload := a.Mcp
		if payload == nil {
			payload = mcpPayload
		}
		if payload == nil {
			return log, fmt.Errorf("mcp payload required for WriteMcpAgent")
		}
		if err := WriteMcpToAgent(a.Path, agentByName(a.Agent), a.Server, payload); err != nil {
			return log, err
		}
		log = append(log, fmt.Sprintf("wrote mcp %s -> %s (%s)", a.Server, a.Path, a.Agent))
	case "record_mcp_origin":
		if a.McpOrigin == nil {
			return log, fmt.Errorf("mcp origin required for record_mcp_origin")
		}
		if err := RecordMcpOrigin(a.Path, a.Server, *a.McpOrigin); err != nil {
			return log, err
		}
		log = append(log, fmt.Sprintf("recorded origin of mcp %s: %s", a.Server, a.McpOrigin.Source))
	case "forget_mcp_origin":
		removed, err := ForgetMcpOrigin(a.Path, a.Server)
		if err != nil {
			return log, err
		}
		if removed {
			log = append(log, fmt.Sprintf("forgot origin of mcp %s", a.Server))
		}
	case "remove_mcp_hub":
		if err := stillTheServer(a, a.Hub); err != nil {
			return log, err
		}
		if err := removeMcpFromJSONHub(a.Hub, a.Server); err != nil {
			return log, err
		}
		log = append(log, fmt.Sprintf("hub remove %s from %s", a.Server, a.Hub))
	case "remove_mcp_agent":
		if err := stillTheServer(a, a.Path); err != nil {
			return log, err
		}
		if err := removeMcpFromAgent(a.Path, a.Agent, a.Server); err != nil {
			return log, err
		}
		forgetMcpWrite(a.Path, a.Server)
		log = append(log, fmt.Sprintf("removed mcp %s from %s (%s)", a.Server, a.Path, a.Agent))
	}
	return log, nil
}

// mcpEntryState is what a config holds for server, "" when it holds nothing or
// cannot be read (the removal itself then reports why).
func mcpEntryState(path, agent, server string) string {
	var root map[string]any
	field := "mcpServers"
	switch agent {
	case "grok":
		field = "mcp_servers"
		was, err := readText(path)
		if err != nil {
			return ""
		}
		if _, err := toml.Decode(string(was.data), &root); err != nil {
			return ""
		}
	default:
		if agent == "opencode" {
			field = "mcp"
		}
		obj, _, err := readJSONObject(path)
		if err != nil {
			return ""
		}
		root = obj
	}
	servers, _ := root[field].(map[string]any)
	found := map[string]any{}
	for name, entry := range servers {
		if NormalizeKey(name) == NormalizeKey(server) {
			found[name] = entry
		}
	}
	if len(found) == 0 {
		return ""
	}
	// Keys marshal sorted, so only a real change differs.
	data, err := json.Marshal(found)
	if err != nil {
		return fmt.Sprint(found)
	}
	return string(data)
}

// stillTheServer fails when the config holds another server under this name
// than the plan showed. One that is gone already needs no removal.
func stillTheServer(a ManageAction, path string) error {
	if now := mcpEntryState(path, a.Agent, a.Server); now != "" && now != a.seen {
		return fmt.Errorf("kept %s in %s: it changed after the plan was made, run again", a.Server, path)
	}
	return nil
}

// deleteNormalized removes every entry whose name is the same MCP key.
// It reports whether a key was present so a missing server is not a rewrite.
func deleteNormalized(obj map[string]any, server string) bool {
	if len(obj) == 0 {
		return false
	}
	want := NormalizeKey(server)
	removed := false
	for name := range obj {
		if NormalizeKey(name) == want {
			delete(obj, name)
			removed = true
		}
	}
	return removed
}

func removeMcpFromJSONHub(hub, server string) error {
	if st, err := os.Stat(hub); err != nil || st.IsDir() {
		return nil
	}
	root, was, err := readJSONObject(hub)
	if err != nil {
		return err
	}
	obj, ok := root["mcpServers"].(map[string]any)
	if !ok || !deleteNormalized(obj, server) {
		return nil
	}
	return writeJSONPretty(hub, was, root)
}

func removeMcpFromAgent(path, agent, server string) error {
	if st, err := os.Stat(path); err != nil || st.IsDir() {
		return nil
	}
	switch agent {
	case "grok":
		return removeMcpFromGrokToml(path, server)
	case "opencode":
		root, was, err := readJSONObject(path)
		if err != nil {
			return err
		}
		obj, ok := root["mcp"].(map[string]any)
		if !ok || !deleteNormalized(obj, server) {
			return nil
		}
		return writeJSONPretty(path, was, root)
	default:
		root, was, err := readJSONObject(path)
		if err != nil {
			return err
		}
		obj, ok := root["mcpServers"].(map[string]any)
		if !ok || !deleteNormalized(obj, server) {
			return nil
		}
		return writeJSONPretty(path, was, root)
	}
}

func removeMcpFromGrokToml(path, server string) error {
	was, err := readText(path)
	if err != nil {
		return err
	}
	var root map[string]any
	if _, err := toml.Decode(string(was.data), &root); err != nil {
		return err
	}
	servers, ok := root["mcp_servers"].(map[string]any)
	if !ok || !deleteNormalized(servers, server) {
		return nil
	}
	var sb strings.Builder
	if err := toml.NewEncoder(&sb).Encode(root); err != nil {
		return err
	}
	return writeConfigFile(path, was, []byte(sb.String()))
}

// ---------- convenience wrappers ----------

func InstallSkill(scope Scope, cwd, source string, agentsFilter []AgentKind, dryRun bool) (*ManagePlan, []string, error) {
	res, err := ResolveSkillSource(source)
	if err != nil {
		return nil, nil, err
	}
	defer res.Cleanup()
	plan, err := PlanInstallSkill(scope, cwd, res.Dir, agentsFilter, res.Origin)
	if err != nil {
		return nil, nil, err
	}
	plan.DryRun = dryRun
	if dryRun {
		return plan, nil, nil
	}
	ensureInstalledGitignored(scope, cwd)
	log, err := ApplyManagePlan(plan, nil)
	return plan, log, err
}

func RemoveSkill(scope Scope, cwd, key string, agentsFilter []AgentKind, purge, dryRun bool) (*ManagePlan, []string, error) {
	plan, err := PlanRemoveSkill(scope, cwd, key, agentsFilter, purge)
	if err != nil {
		return nil, nil, err
	}
	plan.DryRun = dryRun
	if dryRun {
		return plan, nil, nil
	}
	log, err := ApplyManagePlan(plan, nil)
	return plan, log, err
}

func AddMcp(scope Scope, cwd, name string, norm *McpNormalized, agentsFilter []AgentKind, dryRun bool) (*ManagePlan, []string, error) {
	return AddMcpWithOrigin(scope, cwd, name, norm, nil, agentsFilter, dryRun)
}

// AddMcpWithOrigin plans an add and, when origin is set, records where the
// server came from after the config writes succeed.
func AddMcpWithOrigin(scope Scope, cwd, name string, norm *McpNormalized, origin *McpLockEntry, agentsFilter []AgentKind, dryRun bool) (*ManagePlan, []string, error) {
	installed := origin != nil && origin.Registry()
	plan, err := planAddMcp(scope, cwd, name, norm, agentsFilter, installed)
	if err != nil {
		return nil, nil, err
	}
	if origin != nil {
		plan.Actions = append(plan.Actions, ManageAction{
			Kind:      "record_mcp_origin",
			Path:      McpLockPath(scope, cwd),
			Server:    NormalizeKey(name),
			McpOrigin: origin,
		})
	}
	plan.DryRun = dryRun
	if dryRun {
		return plan, nil, nil
	}
	ensureInstalledGitignored(scope, cwd)
	log, err := ApplyManagePlan(plan, norm)
	return plan, log, err
}

func RemoveMcp(scope Scope, cwd, name string, agentsFilter []AgentKind, keepHub, dryRun bool) (*ManagePlan, []string, error) {
	plan, err := PlanRemoveMcp(scope, cwd, name, agentsFilter, keepHub)
	if err != nil {
		return nil, nil, err
	}
	plan.DryRun = dryRun
	if dryRun {
		return plan, nil, nil
	}
	log, err := ApplyManagePlan(plan, nil)
	return plan, log, err
}

// ParseCommandLine — whitespace split with light quote support.
func ParseCommandLine(s string) []string {
	var out []string
	var cur strings.Builder
	var quote rune
	quoted := false // a quoted empty string is still an argument
	for _, ch := range s {
		if quote != 0 {
			if ch == quote {
				quote = 0
			} else {
				cur.WriteRune(ch)
			}
		} else if ch == '"' || ch == '\'' {
			quote, quoted = ch, true
		} else if ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' {
			if cur.Len() > 0 || quoted {
				out = append(out, cur.String())
				cur.Reset()
				quoted = false
			}
		} else {
			cur.WriteRune(ch)
		}
	}
	if cur.Len() > 0 || quoted {
		out = append(out, cur.String())
	}
	return out
}

func McpFromCLI(transport string, command, url *string, enabled *bool) (*McpNormalized, error) {
	var parts []string
	if command != nil {
		parts = ParseCommandLine(*command)
		if len(parts) == 0 || parts[0] == "" {
			return nil, fmt.Errorf("empty --command")
		}
	}
	return McpFromParts(transport, parts, url, enabled)
}

// McpFromParts builds a normalized server from an argv that is already split.
// Registry installs use it so a package spec is never re-parsed as a shell line.
func McpFromParts(transport string, command []string, url *string, enabled *bool) (*McpNormalized, error) {
	requested := strings.ToLower(strings.TrimSpace(transport))
	canonical := CanonicalTransport(&requested, url, len(command) > 0)
	norm := &McpNormalized{
		Transport:  canonical,
		Enabled:    enabled,
		EnvKeys:    []string{},
		Env:        map[string]string{},
		HeaderKeys: []string{},
		Headers:    map[string]string{},
	}
	switch canonical {
	case "stdio":
		if len(command) == 0 {
			return nil, fmt.Errorf("--command required for stdio")
		}
		norm.Command = []string{command[0]}
		if len(command) > 1 {
			norm.Args = append([]string{}, command[1:]...)
		}
	case "http", "sse":
		if url == nil {
			return nil, fmt.Errorf("--url required for %s", requested)
		}
		norm.URL = url
	default:
		return nil, fmt.Errorf("unknown transport '%s' (use stdio|http|sse|remote|local)", requested)
	}
	return norm, nil
}

// lookupProvider resolves a coding-agent provider. The canonical hub
// ("agents") is not a provider and is rejected.
func lookupProvider(name string) (AgentKind, bool) {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" || name == AgentAgents.String() {
		return 0, false
	}
	for _, a := range AllAgents() {
		if a != AgentAgents && a.String() == name {
			return a, true
		}
	}
	return 0, false
}

// ClearProvider deletes what synca put in one provider for a scope: its skills,
// and the MCP servers it added. allMcp removes every MCP server instead. The
// canonical hub is never touched, and neither is a skill synca does not own. A
// skills root that links to a synca home is removed as a link. MCP files keep
// every key that is not a removed server, so a Grok config or Claude settings
// file is not wiped.
func ClearProvider(scope Scope, cwd, name string, dryRun, allMcp bool) ([]string, error) {
	agent, ok := lookupProvider(name)
	if !ok {
		return nil, fmt.Errorf("unknown provider %q", name)
	}
	if scope == ScopeProject && InstalledSkillsDir(scope, cwd) == "" {
		return nil, fmt.Errorf("no project root for project scope")
	}
	if !dryRun {
		unlock, err := lockWrites()
		if err != nil {
			return nil, err
		}
		defer unlock()
	}
	var log []string
	for _, r := range SkillRoots(scope, cwd) {
		if r.Agent != agent {
			continue
		}
		lines, err := clearSkillsRoot(scope, cwd, r.Path, dryRun)
		log = append(log, lines...)
		if err != nil {
			return log, err
		}
	}
	keptMcp := false
	for _, r := range McpConfigPaths(scope, cwd) {
		if r.Agent != agent {
			continue
		}
		lines, kept, err := clearAgentMcp(r.Path, agent, dryRun, allMcp)
		log = append(log, lines...)
		if err != nil {
			return log, err
		}
		keptMcp = keptMcp || kept
	}
	if keptMcp {
		// The hint names the scope: without it the command would act on user scope.
		again := "synca provider clear " + agent.String()
		if scope == ScopeProject {
			again += fmt.Sprintf(" --scope project --cwd %q", ProjectRoot(cwd))
		}
		log = append(log, "to see what removing every MCP server would do, kept ones too: "+again+" --all-mcp --dry-run")
	}
	if len(log) == 0 {
		log = append(log, "nothing to remove")
	}
	return log, nil
}

// clearSkillsRoot removes from one agent's skill folder what synca put there:
// links into a synca home and folders identical to a home's copy. Everything
// else is a person's or another tool's and is kept, with a line that says so.
func clearSkillsRoot(scope Scope, cwd, root string, dryRun bool) ([]string, error) {
	info, err := os.Lstat(root)
	if err != nil {
		return []string{"skills: nothing at " + root}, nil
	}
	homes := []string{LocalSkillsDir(scope, cwd), InstalledSkillsDir(scope, cwd)}
	isLink := info.Mode()&os.ModeSymlink != 0
	for _, home := range homes {
		if pathsEqual(root, home) || (rootAliasesCanonical(root, home) && !isLink) {
			return nil, fmt.Errorf("refusing to delete %s: it is the canonical skills directory", root)
		}
	}
	verb := "removed"
	if dryRun {
		verb = "would remove"
	}
	remove := func(path, kind string) (string, error) {
		if !dryRun {
			if err := RemovePath(path); err != nil {
				return "", err
			}
		}
		return fmt.Sprintf("%s %s %s", verb, kind, path), nil
	}
	if isLink {
		if !linksIntoHome(root, homes) {
			return []string{fmt.Sprintf("kept: %s is a link synca did not make", root)}, nil
		}
		line, err := remove(root, "skills symlink")
		if err != nil {
			return nil, err
		}
		return []string{line}, nil
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	var log []string
	for _, e := range entries {
		if e.Name() == ".DS_Store" {
			continue
		}
		path := filepath.Join(root, e.Name())
		if !ownedSkill(path, e.Name(), homes) {
			log = append(log, fmt.Sprintf("kept: %s is not a synca copy", path))
			continue
		}
		if user := neededBy(scope, cwd, path); user != "" {
			log = append(log, fmt.Sprintf("kept: %s is what %s links to", path, user))
			continue
		}
		line, err := remove(path, "skill")
		if err != nil {
			return log, err
		}
		log = append(log, line)
	}
	if len(log) == 0 {
		log = append(log, "skills: nothing in "+root)
	}
	return log, nil
}

// ownedSkill reports whether the entry in an agent's skill folder can go: a
// link into a synca home, or a second copy of a skill a home holds. A home
// entry that is itself reached through path is not a second copy.
func ownedSkill(path, name string, homes []string) bool {
	st, err := os.Lstat(path)
	if err != nil {
		return false
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return linksIntoHome(path, homes)
	}
	// The home folder need not have the agent folder's name: the key comes
	// from SKILL.md.
	key := skillKeyFromDir(path)
	for _, home := range homes {
		for _, n := range []string{name, key} {
			if !safeName(n) {
				continue
			}
			copyAt := filepath.Join(home, n)
			if !dependsOn(copyAt, path) && redundantDir(path, copyAt) {
				return true
			}
		}
	}
	return false
}

// linksIntoHome reports whether the link at path points at a synca home or into
// one, directly or through further links. A dead link into a home counts.
func linksIntoHome(path string, homes []string) bool {
	for i := 0; i < 40; i++ {
		dest, ok := linkDestination(path)
		if !ok {
			return false
		}
		at := physicalPath(dest)
		for _, home := range homes {
			h := physicalPath(home)
			if h != "" && (at == h || strings.HasPrefix(at, h+string(filepath.Separator))) {
				return true
			}
		}
		path = dest
	}
	return false
}

// clearAgentMcp removes from one agent config the servers synca added and has
// not seen changed since, or every server with all. kept reports that a server
// stayed.
func clearAgentMcp(path string, agent AgentKind, dryRun, all bool) (log []string, kept bool, err error) {
	if _, err := os.Lstat(path); err != nil {
		return []string{"mcp: nothing at " + path}, false, nil
	}
	root, servers, was, err := readMcpTable(path, agent)
	if err != nil {
		return nil, false, err
	}
	if len(servers) == 0 {
		return []string{"mcp: no servers in " + path}, false, nil
	}
	record, recordErr := loadMcpWritten()
	verb := "removed"
	if dryRun {
		verb = "would remove"
	}
	var removed []string
	for _, name := range sortedKeys(servers) {
		why := ""
		switch {
		case all:
		case recordErr != nil:
			why = "synca cannot read its record: " + recordErr.Error()
		case record.hash(path, name) == "":
			why = "synca has no record of adding it"
		case record.hash(path, name) != mcpEntryHash(servers[name]):
			why = "it changed after synca wrote it"
		}
		if why != "" {
			log = append(log, fmt.Sprintf("kept: mcp server %q in %s: %s", name, path, why))
			kept = true
			continue
		}
		removed = append(removed, name)
		log = append(log, fmt.Sprintf("%s mcp server %q from %s", verb, name, path))
	}
	if dryRun || len(removed) == 0 {
		return log, kept, nil
	}
	for _, name := range removed {
		delete(servers, name)
	}
	if len(servers) == 0 {
		delete(root, mcpTableKey(agent))
	}
	if agent == AgentGrok {
		var sb strings.Builder
		if err := toml.NewEncoder(&sb).Encode(root); err != nil {
			return nil, kept, err
		}
		err = writeConfigFile(path, was, []byte(sb.String()))
	} else {
		err = writeJSONPretty(path, was, root)
	}
	if err != nil {
		return nil, kept, err
	}
	for _, name := range removed {
		forgetMcpWrite(path, name)
	}
	return log, kept, nil
}
