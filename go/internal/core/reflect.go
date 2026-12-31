package core

// Reflect mirrors one scope's skills, MCP servers, instructions and hooks into
// another folder on this machine, for example an agent bot folder. The source
// stays canonical: a target entry is a symlink into a source home, a server
// entry synca recorded, a managed block, or a hook group in the target's
// Claude settings. Files the target already had are never overwritten; they
// are reported as conflicts instead.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// The kinds a reflection can carry, in plan order.
const (
	ReflectSkills       = "skills"
	ReflectMcp          = "mcp"
	ReflectInstructions = "instructions"
	ReflectHooks        = "hooks"
)

// ReflectKinds lists every kind, in the order reflect applies them.
func ReflectKinds() []string {
	return []string{ReflectSkills, ReflectMcp, ReflectInstructions, ReflectHooks}
}

// ParseReflectKinds reads a --kinds value. Empty selects every kind. An
// unknown kind is an error, never skipped.
func ParseReflectKinds(s string) ([]string, error) {
	if strings.TrimSpace(s) == "" {
		return ReflectKinds(), nil
	}
	var out []string
	for _, p := range strings.Split(s, ",") {
		p = strings.ToLower(strings.TrimSpace(p))
		if p == "" {
			continue
		}
		known := false
		for _, k := range ReflectKinds() {
			if k == p {
				known = true
				break
			}
		}
		if !known {
			return nil, fmt.Errorf("unknown kind %q in --kinds (%s)", p, strings.Join(ReflectKinds(), ", "))
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("--kinds needs a kind (%s)", strings.Join(ReflectKinds(), ", "))
	}
	return out, nil
}

// ---------- manifest ----------

// Reflection is one stored source → target pairing.
type Reflection struct {
	// Target is the absolute folder that receives the reflection.
	Target string `json:"target"`
	Scope  string `json:"scope"`
	// SourceRoot is the home (user scope) or git root (project scope) the
	// kinds are read from.
	SourceRoot string   `json:"source_root"`
	Kinds      []string `json:"kinds"`
	// CreatedFiles lists files reflect created whole, so remove can delete
	// them again when nothing of the target's own is left inside.
	CreatedFiles []string `json:"created_files,omitempty"`
	CreatedAt    string   `json:"created_at"`
}

// HasKind reports whether the reflection carries one kind.
func (r Reflection) HasKind(kind string) bool {
	for _, k := range r.Kinds {
		if k == kind {
			return true
		}
	}
	return false
}

type reflectionsFile struct {
	Version     int          `json:"version"`
	Reflections []Reflection `json:"reflections"`
}

// ReflectionsPath is where the machine keeps its reflections. Target folders
// are absolute local paths, so the manifest is machine state, never committed.
func ReflectionsPath() string {
	return filepath.Join(HomeDir(), ".synca", "reflections.json")
}

// LoadReflections reads the manifest. A missing file means no reflections.
func LoadReflections() ([]Reflection, error) {
	data, err := os.ReadFile(ReflectionsPath())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var f reflectionsFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("%s is not valid JSON: %w", ReflectionsPath(), err)
	}
	return f.Reflections, nil
}

// SaveReflections writes the manifest. Missing entries are dropped, so an
// empty list removes the file's content rather than keeping an empty shell.
func SaveReflections(recs []Reflection) error {
	if len(recs) == 0 {
		_ = os.Remove(ReflectionsPath())
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(ReflectionsPath()), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(reflectionsFile{Version: 1, Reflections: recs}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(ReflectionsPath(), data, 0o600)
}

// sameReflectTarget compares two targets the way the machine resolves them,
// so a link-heavy path (/var on macOS, say) matches its stored real form.
func sameReflectTarget(a, b string) bool {
	return pathsEqual(physicalPath(a), physicalPath(b))
}

// SaveReflection inserts or replaces the record for the same target and saves.
func SaveReflection(rec Reflection) error {
	recs, err := LoadReflections()
	if err != nil {
		return err
	}
	replaced := false
	for i := range recs {
		if sameReflectTarget(recs[i].Target, rec.Target) {
			recs[i] = rec
			replaced = true
			break
		}
	}
	if !replaced {
		recs = append(recs, rec)
	}
	return SaveReflections(recs)
}

// ForgetReflection drops the record for target and saves.
func ForgetReflection(target string) error {
	recs, err := LoadReflections()
	if err != nil {
		return err
	}
	var kept []Reflection
	for _, r := range recs {
		if !sameReflectTarget(r.Target, target) {
			kept = append(kept, r)
		}
	}
	return SaveReflections(kept)
}

// FindReflection returns the record for target, or nil.
func FindReflection(target string) *Reflection {
	recs, err := LoadReflections()
	if err != nil {
		return nil
	}
	for i := range recs {
		if sameReflectTarget(recs[i].Target, target) {
			return &recs[i]
		}
	}
	return nil
}

// ---------- plan ----------

// ReflectAction is one step of a reflection plan. Kind is a snake_case tag;
// only the fields of that kind are set. Mcp carries the definition a
// reflect_write_mcp writes and seen the entry a removal guards, both private
// to one run: they are never part of the JSON plan.
type ReflectAction struct {
	Kind     string         `json:"kind"`
	Path     string         `json:"path,omitempty"`
	From     string         `json:"from,omitempty"`
	Link     string         `json:"link,omitempty"`
	SkillKey string         `json:"skill_key,omitempty"`
	Server   string         `json:"server,omitempty"`
	Reason   string         `json:"reason,omitempty"`
	Mcp      *McpNormalized `json:"-"`
	seen     string
}

// scopeFromString reads the scope a record or plan carries.
func scopeFromString(s string) Scope {
	if s == ScopeProject.String() {
		return ScopeProject
	}
	return ScopeUser
}

func (p *ReflectPlan) scope() Scope { return scopeFromString(p.Scope) }

// ReflectPlan is what one reflection would do. Hooks carries the hooks plan
// for the target's Claude settings file, the way sync all embeds one.
type ReflectPlan struct {
	DryRun     bool            `json:"dry_run"`
	Target     string          `json:"target"`
	Scope      string          `json:"scope"`
	SourceRoot string          `json:"source_root"`
	Kinds      []string        `json:"kinds"`
	Actions    []ReflectAction `json:"actions"`
	Hooks      *HooksPlan      `json:"hooks,omitempty"`
	Notes      []string        `json:"notes,omitempty"`
}

// reflectSourceHomes returns the two homes of a source root, installed first,
// the order every other planner uses.
func reflectSourceHomes(scope Scope, sourceRoot string) (installed, local string) {
	return InstalledSkillsDir(scope, sourceRoot), LocalSkillsDir(scope, sourceRoot)
}

// ValidateReflectTarget refuses a target a reflection must not write into: a
// missing folder, a synca home, or a folder between the target and a source
// home in either direction.
func ValidateReflectTarget(target string, scope Scope, cwd string) error {
	if strings.TrimSpace(target) == "" {
		return errors.New("target folder is required")
	}
	if !filepath.IsAbs(target) {
		return fmt.Errorf("target must be an absolute path: %s", target)
	}
	st, err := os.Stat(target)
	if err != nil {
		return fmt.Errorf("target folder not found: %s", target)
	}
	if !st.IsDir() {
		return fmt.Errorf("target is not a folder: %s", target)
	}
	real, err := filepath.EvalSymlinks(target)
	if err == nil {
		target = real
	}
	target = physicalPath(target)
	if scope == ScopeProject && ProjectRoot(cwd) == "" {
		return errors.New("no project root for project scope")
	}
	bad := func(what string) error {
		return fmt.Errorf("refusing to reflect %s into %s: %s", scope, target, what)
	}
	if pathsEqual(target, physicalPath(HomeDir())) {
		return bad("it is the home directory")
	}
	homes := []string{}
	for _, root := range []string{InstalledRoot(scope, cwd), LocalRoot(scope, cwd)} {
		if root != "" {
			homes = append(homes, root, filepath.Join(root, "skills"))
		}
	}
	if scope == ScopeProject {
		homes = append(homes, ProjectRoot(cwd))
	}
	for _, h := range homes {
		if h == "" {
			continue
		}
		hp := physicalPath(h)
		if within(target, hp) || within(hp, target) {
			return bad(fmt.Sprintf("it contains or sits inside %s", h))
		}
	}
	return nil
}

// sourceSkill is one skill of the source scope with the directory a target
// link should point at.
type sourceSkill struct {
	key      string
	dir      string // real directory of the chosen copy
	conflict string // non-empty when the two homes disagree
}

// scanSourceSkills reads the two homes of the source scope and picks one
// directory per skill key. Two homes that disagree are a conflict; keep-source
// prefers the home that owns the skill by origin, the way sync does.
func scanSourceSkills(scope Scope, sourceRoot string, policy ConflictPolicy) []sourceSkill {
	installed, local := reflectSourceHomes(scope, sourceRoot)
	lock := ReadLock(scope, sourceRoot)
	type homeCopy struct {
		hash string
		dir  string
	}
	byKey := map[string][2]*homeCopy{} // [installed, local]
	var order []string
	for i, home := range []string{installed, local} {
		entries, err := os.ReadDir(home)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if isSyncaTemp(e.Name()) || e.Name() == ".DS_Store" {
				continue
			}
			path := filepath.Join(home, e.Name())
			real := path
			if r, err := filepath.EvalSymlinks(path); err == nil {
				real = r
			} else if isDanglingLink(path) {
				continue
			}
			st, err := os.Stat(real)
			if err != nil || !st.IsDir() {
				continue
			}
			key := NormalizeKey(SkillDisplayName(real))
			if key == "" || !safeName(key) {
				continue
			}
			hash, err := HashSkillDir(real)
			if err != nil {
				continue
			}
			pair := byKey[key]
			if pair[i] == nil {
				if i == 0 {
					pair[0] = &homeCopy{hash, real}
				} else {
					pair[1] = &homeCopy{hash, real}
				}
				byKey[key] = pair
				order = append(order, key)
			}
		}
	}
	var out []sourceSkill
	for _, key := range order {
		pair := byKey[key]
		l, r := pair[0], pair[1]
		s := sourceSkill{key: key}
		switch {
		case l != nil && r != nil:
			if l.hash == r.hash {
				s.dir = l.dir
			} else if policy == ConflictKeepSource {
				if remote := lock[key].Remote(); remote {
					s.dir = l.dir
				} else {
					s.dir = r.dir
				}
			} else {
				s.conflict = "the two homes hold different copies; run: synca sync skills --key " + key
			}
		case l != nil:
			s.dir = l.dir
		case r != nil:
			s.dir = r.dir
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].key < out[j].key })
	return out
}

// withinSourceHomes reports whether a target entry that resolves to real is a
// reflect-made link: it points into one of the source homes.
func withinSourceHomes(real string, homes ...string) bool {
	for _, h := range homes {
		hp := physicalPath(h)
		if hp != "" && (real == hp || strings.HasPrefix(real, hp+string(filepath.Separator))) {
			return true
		}
	}
	return false
}

// planReflectSkills fills the skills actions of one plan.
func planReflectSkills(plan *ReflectPlan, policy ConflictPolicy) {
	source := filepath.Join(plan.Target, "skills")
	installed, local := reflectSourceHomes(plan.scope(), plan.SourceRoot)
	homes := []string{}
	if installed != "" {
		homes = append(homes, installed)
	}
	if local != "" {
		homes = append(homes, local)
	}
	skills := scanSourceSkills(plan.scope(), plan.SourceRoot, policy)
	if len(skills) == 0 {
		plan.Notes = append(plan.Notes, "skills: the source homes hold no skills")
	}
	for _, s := range skills {
		link := filepath.Join(source, s.key)
		if s.conflict != "" {
			plan.Actions = append(plan.Actions, ReflectAction{
				Kind: "reflect_conflict_skill", Link: link, SkillKey: s.key, Reason: s.conflict,
			})
			continue
		}
		st, err := os.Lstat(link)
		switch {
		case err != nil:
			plan.Actions = append(plan.Actions, ReflectAction{
				Kind: "reflect_link_skill", Link: link, From: s.dir, SkillKey: s.key,
			})
		case st.Mode()&os.ModeSymlink != 0:
			dest, _ := linkDestination(link)
			real := physicalPath(dest)
			switch {
			case sameTree(real, s.dir):
				plan.Actions = append(plan.Actions, ReflectAction{
					Kind: "reflect_keep_skill", Link: link, SkillKey: s.key, Reason: "already linked",
				})
			case withinSourceHomes(real, homes...):
				// Ours, pointing at the other home: relink to the chosen one.
				plan.Actions = append(plan.Actions, ReflectAction{
					Kind: "reflect_relink_skill", Link: link, From: s.dir, SkillKey: s.key,
				})
			case policy == ConflictKeepSource:
				plan.Actions = append(plan.Actions, ReflectAction{
					Kind: "reflect_relink_skill", Link: link, From: s.dir, SkillKey: s.key,
					Reason: "keep-source over a foreign link",
				})
			default:
				plan.Actions = append(plan.Actions, ReflectAction{
					Kind: "reflect_conflict_skill", Link: link, SkillKey: s.key,
					Reason: "path links to something else (not overwriting)",
				})
			}
		case sameTree(link, s.dir):
			// A real copy of the source: a link means one canonical copy again.
			plan.Actions = append(plan.Actions, ReflectAction{
				Kind: "reflect_relink_skill", Link: link, From: s.dir, SkillKey: s.key,
				Reason: "replacing an exact copy with a link",
			})
		case policy == ConflictKeepSource:
			plan.Actions = append(plan.Actions, ReflectAction{
				Kind: "reflect_relink_skill", Link: link, From: s.dir, SkillKey: s.key,
				Reason: "keep-source over differing content (the old folder is backed up)",
			})
		default:
			plan.Actions = append(plan.Actions, ReflectAction{
				Kind: "reflect_conflict_skill", Link: link, SkillKey: s.key,
				Reason: "path exists with its own content (not overwriting)",
			})
		}
	}
	// Links into the source homes whose skill is gone are ours to remove.
	entries, err := os.ReadDir(source)
	if err != nil {
		return
	}
	live := map[string]bool{}
	for _, s := range skills {
		live[s.key] = true
	}
	for _, e := range entries {
		if isSyncaTemp(e.Name()) {
			continue
		}
		path := filepath.Join(source, e.Name())
		st, err := os.Lstat(path)
		if err != nil || st.Mode()&os.ModeSymlink == 0 {
			continue
		}
		dest, _ := linkDestination(path)
		if !withinSourceHomes(physicalPath(dest), homes...) {
			continue
		}
		key := NormalizeKey(e.Name())
		if live[key] {
			continue
		}
		plan.Actions = append(plan.Actions, ReflectAction{
			Kind: "reflect_unlink_skill", Path: path, SkillKey: key,
			Reason: "the source no longer has this skill",
		})
	}
}

// applyReflectSkills performs the skills actions of a plan.
func applyReflectSkills(plan *ReflectPlan) ([]string, error) {
	var log []string
	var firstErr error
	fail := func(err error) {
		if firstErr == nil {
			firstErr = err
		}
	}
	for _, a := range plan.Actions {
		switch a.Kind {
		case "reflect_link_skill", "reflect_relink_skill":
			overwrite := a.Reason != ""
			if err := placeSkillLink(a.Link, a.From, "reflect", &log, overwrite); err != nil {
				fail(fmt.Errorf("%s %s: %w", a.Kind, a.SkillKey, err))
			}
		case "reflect_unlink_skill":
			if st, err := os.Lstat(a.Path); err != nil || st.Mode()&os.ModeSymlink == 0 {
				log = append(log, "kept "+a.Path+": it is no longer a link")
				continue
			}
			if err := RemovePath(a.Path); err != nil {
				fail(fmt.Errorf("reflect_unlink_skill %s: %w", a.Path, err))
				continue
			}
			log = append(log, "unlinked "+a.Path)
		}
	}
	return log, firstErr
}

// ---------- mcp ----------

// sourceServers reads the two hubs of the source scope and picks one
// definition per server key. Two hubs that disagree are a conflict; keep-source
// prefers the installed hub, which owns registry installs.
func sourceServers(scope Scope, sourceRoot string, policy ConflictPolicy) (map[string]*McpNormalized, map[string]string) {
	read := func(path string) map[string]McpNormalized {
		out, err := ReadMcpServers(AgentAgents, path)
		if err != nil {
			return nil
		}
		return out
	}
	in, lo := read(McpOriginalPath(scope, sourceRoot, true)), read(McpOriginalPath(scope, sourceRoot, false))
	seen := map[string]bool{}
	var keys []string
	for _, set := range []map[string]McpNormalized{in, lo} {
		for name := range set {
			key := NormalizeKey(name)
			if !seen[key] {
				seen[key] = true
				keys = append(keys, key)
			}
		}
	}
	sort.Strings(keys)
	out := map[string]*McpNormalized{}
	conflicts := map[string]string{}
	for _, key := range keys {
		inDef, loDef := lookupNormalized(in, key), lookupNormalized(lo, key)
		switch {
		case inDef == nil && loDef == nil:
		case loDef == nil:
			out[key] = inDef
		case inDef == nil:
			out[key] = loDef
		case McpFingerprint(inDef) == McpFingerprint(loDef):
			out[key] = inDef
		case policy == ConflictKeepSource:
			out[key] = inDef
		default:
			conflicts[key] = "the two hubs define it differently; resolve it in the source scope"
		}
	}
	return out, conflicts
}

// planReflectMcp fills the mcp actions of one plan.
func planReflectMcp(plan *ReflectPlan, policy ConflictPolicy) {
	target := filepath.Join(plan.Target, ".mcp.json")
	servers, conflicts := sourceServers(plan.scope(), plan.SourceRoot, policy)
	record, recordErr := loadMcpWritten()
	if len(servers) == 0 {
		plan.Notes = append(plan.Notes, "mcp: the source hubs hold no servers")
	}
	existing := map[string]McpNormalized{}
	if cur, err := ReadMcpServers(AgentClaude, target); err == nil {
		existing = cur
	}
	// recorded reports whether the target's entry still is the one synca
	// wrote: the record holds the hash of the entry as stored, the same hash
	// every other command records.
	recorded := func(name string) bool {
		if recordErr != nil {
			return false
		}
		h := record.hash(physicalPath(target), name)
		_, cur := mcpEntryHashAt(target, AgentClaude, name)
		return h != "" && h == cur
	}
	for _, key := range sortedKeys(servers) {
		if why := conflicts[key]; why != "" {
			plan.Actions = append(plan.Actions, ReflectAction{
				Kind: "reflect_conflict_mcp", Path: target, Server: key, Reason: why,
			})
			continue
		}
		name, cur := entryNameNormalized(existing, key), lookupNormalized(existing, key)
		switch {
		case cur == nil:
			plan.Actions = append(plan.Actions, ReflectAction{
				Kind: "reflect_write_mcp", Path: target, Server: key, Mcp: servers[key],
			})
		case McpFingerprint(cur) == McpFingerprint(servers[key]):
			plan.Actions = append(plan.Actions, ReflectAction{
				Kind: "reflect_keep_mcp", Path: target, Server: key, Reason: "already the same",
			})
		case recorded(name):
			plan.Actions = append(plan.Actions, ReflectAction{
				Kind: "reflect_write_mcp", Path: target, Server: key, Mcp: servers[key],
			})
		case policy == ConflictKeepSource:
			plan.Actions = append(plan.Actions, ReflectAction{
				Kind: "reflect_write_mcp", Path: target, Server: key, Mcp: servers[key],
				Reason: "keep-source over a definition synca did not write (the old file is backed up)",
			})
		default:
			plan.Actions = append(plan.Actions, ReflectAction{
				Kind: "reflect_conflict_mcp", Path: target, Server: key,
				Reason: "the target defines it differently and synca has no record of writing it (not overwriting)",
			})
		}
	}
	// Servers synca wrote that the source no longer has are removed, so a
	// removed server leaves the target the way it came.
	for _, name := range sortedKeys(existing) {
		if _, ok := servers[NormalizeKey(name)]; ok {
			continue
		}
		if !recorded(name) {
			continue
		}
		plan.Actions = append(plan.Actions, ReflectAction{
			Kind: "reflect_remove_mcp", Path: target, Server: name,
			Reason: "the source no longer has this server",
			seen:   mcpEntryState(target, AgentClaude.String(), name),
		})
	}
}

// lookupNormalized returns the entry under any spelling of key.
func lookupNormalized(servers map[string]McpNormalized, key string) *McpNormalized {
	for name, norm := range servers {
		if NormalizeKey(name) == key {
			n := norm
			return &n
		}
	}
	return nil
}

// entryNameNormalized is the name the target file already uses for a server
// key, the way entryName works on a raw map.
func entryNameNormalized(servers map[string]McpNormalized, key string) string {
	for _, name := range sortedKeys(servers) {
		if NormalizeKey(name) == key {
			return name
		}
	}
	return key
}

// applyReflectMcp performs the mcp actions of a plan, marking the files it
// created in rec.
func applyReflectMcp(plan *ReflectPlan, rec *Reflection) ([]string, error) {
	var log []string
	var firstErr error
	fail := func(err error) {
		if firstErr == nil {
			firstErr = err
		}
	}
	for _, a := range plan.Actions {
		switch a.Kind {
		case "reflect_write_mcp":
			if _, err := os.Stat(a.Path); os.IsNotExist(err) {
				rec.addCreatedFile(a.Path)
			}
			if a.Mcp == nil {
				fail(fmt.Errorf("no source definition for mcp %s", a.Server))
				continue
			}
			if err := putMcp(a.Path, AgentClaude, a.Server, a.Mcp, true); err != nil {
				fail(fmt.Errorf("reflect_write_mcp %s: %w", a.Server, err))
				continue
			}
			log = append(log, fmt.Sprintf("wrote mcp %s -> %s", a.Server, a.Path))
		case "reflect_remove_mcp":
			if err := stillTheServer(ManageAction{Path: a.Path, Agent: AgentClaude.String(), Server: a.Server, seen: a.seen}, a.Path); err != nil {
				log = append(log, "kept: "+err.Error())
				continue
			}
			if err := removeMcpFromAgent(a.Path, AgentClaude.String(), a.Server); err != nil {
				fail(fmt.Errorf("reflect_remove_mcp %s: %w", a.Server, err))
				continue
			}
			forgetMcpWrite(a.Path, a.Server)
			log = append(log, fmt.Sprintf("removed mcp %s from %s", a.Server, a.Path))
		}
	}
	return log, firstErr
}

// ---------- instructions ----------

const (
	reflectBlockBegin = "<!-- BEGIN synca reflect (managed; do not edit) -->"
	reflectBlockEnd   = "<!-- END synca reflect -->"
)

// sourceInstructions returns the instructions file of a source scope: AGENTS.md
// in the installed home (user) or the git root (project), the same homes the
// other kinds read from.
func sourceInstructions(scope Scope, sourceRoot string) string {
	if scope == ScopeUser {
		return filepath.Join(InstalledRoot(ScopeUser, sourceRoot), "AGENTS.md")
	}
	return filepath.Join(sourceRoot, "AGENTS.md")
}

// splitReflectBlock cuts a managed block out of text. before and after keep
// the content around it; found is false when the file has no block.
func splitReflectBlock(text string) (before, body, after string, found bool) {
	i := strings.Index(text, reflectBlockBegin)
	if i < 0 {
		return text, "", "", false
	}
	start := i + len(reflectBlockBegin)
	rest := text[start:]
	j := strings.Index(rest, reflectBlockEnd)
	if j < 0 {
		// An unterminated block is foreign text; never touch it.
		return text, "", "", false
	}
	body = rest[:j]
	after = rest[j+len(reflectBlockEnd):]
	return text[:i], body, after, true
}

// renderReflectBlock places content in a managed block between before and
// after, with one blank line of padding where there is other content. The
// result always ends with a newline.
func renderReflectBlock(before, after, content string) string {
	block := reflectBlockBegin + "\n" + strings.Trim(content, "\n") + "\n" + reflectBlockEnd
	return joinAroundBlock(before, after, block)
}

// joinAroundBlock stitches before and after around middle, which may be empty.
// The result ends with one newline, or is empty when nothing is left.
func joinAroundBlock(before, after, middle string) string {
	head := strings.TrimRight(before, "\n")
	tail := strings.TrimLeft(strings.TrimRight(after, "\n"), "\n")
	mid := strings.Trim(middle, "\n")
	if mid == "" {
		switch {
		case head == "":
			if tail == "" {
				return ""
			}
			return tail + "\n"
		case tail == "":
			return head + "\n"
		default:
			return head + "\n\n" + tail + "\n"
		}
	}
	switch {
	case head == "" && tail == "":
		return mid + "\n"
	case head == "":
		return mid + "\n\n" + tail + "\n"
	case tail == "":
		return head + "\n\n" + mid + "\n"
	default:
		return head + "\n\n" + mid + "\n\n" + tail + "\n"
	}
}

// planReflectInstructions fills the instructions actions of one plan.
func planReflectInstructions(plan *ReflectPlan) {
	src := sourceInstructions(plan.scope(), plan.SourceRoot)
	target := filepath.Join(plan.Target, "AGENTS.md")
	data, err := os.ReadFile(src)
	if err != nil {
		plan.Actions = append(plan.Actions, ReflectAction{
			Kind: "reflect_skip_instructions", Path: target,
			Reason: "the source has no AGENTS.md at " + src,
		})
		return
	}
	content := strings.TrimSpace(string(data))
	if content == "" {
		plan.Actions = append(plan.Actions, ReflectAction{
			Kind: "reflect_skip_instructions", Path: target,
			Reason: "the source AGENTS.md is empty: " + src,
		})
		return
	}
	text := readFileString(target)
	_, body, _, found := splitReflectBlock(text)
	switch {
	case found && strings.TrimSpace(body) == content:
		plan.Actions = append(plan.Actions, ReflectAction{
			Kind: "reflect_keep_instructions", Path: target, Reason: "block already current",
		})
		return
	case !found && strings.Contains(text, reflectBlockBegin):
		// An unterminated block is foreign text; never touch the file.
		plan.Actions = append(plan.Actions, ReflectAction{
			Kind: "reflect_skip_instructions", Path: target,
			Reason: "its AGENTS.md holds an unterminated synca reflect block; fix the markers first",
		})
		return
	}
	plan.Actions = append(plan.Actions, ReflectAction{
		Kind: "reflect_write_instructions", Path: target, From: src,
	})
}

// applyReflectInstructions performs the instructions actions of a plan. Every
// write replaces only the text between the markers; the rest of the file, when
// there is one, is backed up and kept byte for byte.
func applyReflectInstructions(plan *ReflectPlan, rec *Reflection) ([]string, error) {
	var log []string
	for _, a := range plan.Actions {
		if a.Kind != "reflect_write_instructions" && a.Kind != "reflect_remove_instructions" {
			continue
		}
		content := ""
		if a.Kind == "reflect_write_instructions" {
			data, err := os.ReadFile(a.From)
			if err != nil {
				return log, fmt.Errorf("reflect_write_instructions: %w", err)
			}
			content = strings.TrimSpace(string(data))
		}
		was, err := readText(a.Path)
		if err != nil && !os.IsNotExist(err) {
			return log, fmt.Errorf("%s: %w", a.Kind, err)
		}
		existed := was.exists
		before, _, after, found := splitReflectBlock(string(was.data))
		if a.Kind == "reflect_remove_instructions" && !found {
			continue
		}
		var next string
		if a.Kind == "reflect_write_instructions" {
			next = renderReflectBlock(before, after, content)
			if existed && next == string(was.data) {
				continue
			}
			if !existed {
				rec.addCreatedFile(a.Path)
			}
		} else {
			next = joinAroundBlock(before, after, "")
		}
		if existed {
			if bak, err := backupHookFile(a.Path); err != nil {
				return log, fmt.Errorf("backup %s: %w", a.Path, err)
			} else if bak != "" {
				log = append(log, "backup "+bak)
			}
		}
		if err := os.MkdirAll(filepath.Dir(a.Path), 0o755); err != nil {
			return log, err
		}
		if err := atomicReplace(a.Path, []byte(next), 0o644, func() error { return was.unchanged(a.Path) }); err != nil {
			return log, fmt.Errorf("%s: %w", a.Kind, err)
		}
		if a.Kind == "reflect_write_instructions" {
			log = append(log, fmt.Sprintf("wrote instructions block -> %s", a.Path))
		} else {
			log = append(log, fmt.Sprintf("removed instructions block from %s", a.Path))
			// A file reflect created and that holds nothing of the target's
			// own goes away with the reflection.
			if next == "" && rec.hasCreatedFile(a.Path) {
				if err := os.Remove(a.Path); err == nil {
					log = append(log, "removed empty "+a.Path)
				}
			}
		}
	}
	return log, nil
}

// planReflectInstructionsRemove fills the instructions actions of a removal.
func planReflectInstructionsRemove(plan *ReflectPlan) {
	target := filepath.Join(plan.Target, "AGENTS.md")
	if _, _, _, found := splitReflectBlock(readFileString(target)); found {
		plan.Actions = append(plan.Actions, ReflectAction{
			Kind: "reflect_remove_instructions", Path: target,
		})
	}
}

func readFileString(path string) string {
	data, _ := os.ReadFile(path)
	return string(data)
}

// ---------- hooks ----------

// reflectHooksAdapter is the Claude adapter retargeted at a folder. The bot
// folder's agent reads hooks from .claude/settings.json the same way the user's
// own Claude does.
func reflectHooksAdapter(target string) hookAdapter {
	for _, ad := range hookAdapters() {
		if ad.agent == AgentClaude {
			ad.path = func() string { return filepath.Join(target, ".claude", "settings.json") }
			ad.present = func() bool { return true }
			return ad
		}
	}
	return hookAdapter{}
}

// planReflectHooks plans the hooks half of a reflection. removal plans the
// removal of every group synca wrote at the target.
func planReflectHooks(plan *ReflectPlan, removal bool, policy ConflictPolicy) error {
	if !HooksHubExists() {
		plan.Notes = append(plan.Notes, "hooks: no hub at "+filepath.Join(HomeDir(), ".agents", "hooks.json")+"; skipped")
		return nil
	}
	hub, err := LoadHooksFile()
	if err != nil {
		return err
	}
	trust, err := LoadTrust()
	if err != nil {
		return err
	}
	lock, err := LoadHookLock()
	if err != nil {
		return err
	}
	ids := make([]string, 0, len(hub.Hooks))
	for id := range hub.Hooks {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	if removal {
		hub = &HooksFile{Version: hub.Version, Hooks: map[string]Hook{}}
		ids = nil
	}
	ad := reflectHooksAdapter(plan.Target)
	hp := &HooksPlan{DryRun: plan.DryRun, Scope: ScopeUser.String(), Actions: []HookAction{}, basis: hooksBasis(hub, trust)}
	untrusted := map[string]bool{}
	edit, err := planSharedFile(hp, ad, hub, ids, trust, lock, policy, untrusted)
	if err != nil {
		return err
	}
	if edit != nil {
		hp.edits = append(hp.edits, edit)
	}
	hp.Untrusted = len(untrusted)
	plan.Hooks = hp
	return nil
}

// ---------- whole plan ----------

func (r *Reflection) addCreatedFile(path string) {
	if r.hasCreatedFile(path) {
		return
	}
	r.CreatedFiles = append(r.CreatedFiles, path)
}

func (r *Reflection) hasCreatedFile(path string) bool {
	for _, p := range r.CreatedFiles {
		if sameReflectTarget(p, path) {
			return true
		}
	}
	return false
}

// PlanReflectAdd validates the target and plans the first reflection. The
// record it returns is not saved until the plan applies.
func PlanReflectAdd(scope Scope, cwd, target string, kinds []string, policy ConflictPolicy) (*ReflectPlan, *Reflection, error) {
	if err := ValidateReflectTarget(target, scope, cwd); err != nil {
		return nil, nil, err
	}
	sourceRoot := HomeDir()
	if scope == ScopeProject {
		sourceRoot = ProjectRoot(cwd)
	}
	rec := Reflection{
		Target:     physicalPath(target),
		Scope:      scope.String(),
		SourceRoot: sourceRoot,
		Kinds:      kinds,
		CreatedAt:  time.Now().UTC().Format(time.RFC3339),
	}
	if prev := FindReflection(rec.Target); prev != nil {
		rec.CreatedFiles = prev.CreatedFiles
	}
	plan := newReflectPlan(rec)
	fillReflectPlan(plan, rec, policy, false)
	return plan, &rec, nil
}

// PlanReflectSync plans a re-run of one stored reflection.
func PlanReflectSync(rec Reflection, policy ConflictPolicy) (*ReflectPlan, error) {
	if st, err := os.Stat(rec.SourceRoot); err != nil || !st.IsDir() {
		return nil, fmt.Errorf("the source root is gone: %s (remove the reflection: synca reflect remove %s)", rec.SourceRoot, rec.Target)
	}
	plan := newReflectPlan(rec)
	fillReflectPlan(plan, rec, policy, false)
	return plan, nil
}

// PlanReflectRemove plans the undo of one stored reflection: everything synca
// wrote for it is removed or restored; everything else stays.
func PlanReflectRemove(rec Reflection) (*ReflectPlan, error) {
	plan := newReflectPlan(rec)
	fillReflectPlan(plan, rec, ConflictSkip, true)
	return plan, nil
}

func newReflectPlan(rec Reflection) *ReflectPlan {
	return &ReflectPlan{
		Target:     rec.Target,
		Scope:      rec.Scope,
		SourceRoot: rec.SourceRoot,
		Kinds:      rec.Kinds,
		Actions:    []ReflectAction{},
		Notes:      []string{},
	}
}

func fillReflectPlan(plan *ReflectPlan, rec Reflection, policy ConflictPolicy, removal bool) {
	if !removal {
		if st, err := os.Stat(plan.Target); err != nil || !st.IsDir() {
			plan.Notes = append(plan.Notes, "target folder is gone: "+plan.Target)
			return
		}
	}
	for _, kind := range rec.Kinds {
		switch kind {
		case ReflectSkills:
			if removal {
				planRemoveSkills(plan, rec)
			} else {
				planReflectSkills(plan, policy)
			}
		case ReflectMcp:
			if removal {
				planRemoveMcp(plan, rec)
			} else {
				planReflectMcp(plan, policy)
			}
		case ReflectInstructions:
			if removal {
				planReflectInstructionsRemove(plan)
			} else {
				planReflectInstructions(plan)
			}
		case ReflectHooks:
			if err := planReflectHooks(plan, removal, policy); err != nil {
				plan.Notes = append(plan.Notes, "hooks: "+err.Error())
			}
		}
	}
}

// planRemoveSkills undoes the skills half: links into the source homes go,
// whatever the target had on its own stays.
func planRemoveSkills(plan *ReflectPlan, rec Reflection) {
	source := filepath.Join(rec.Target, "skills")
	installed, local := reflectSourceHomes(scopeFromString(rec.Scope), rec.SourceRoot)
	homes := []string{installed, local}
	entries, err := os.ReadDir(source)
	if err != nil {
		return
	}
	for _, e := range entries {
		if isSyncaTemp(e.Name()) {
			continue
		}
		path := filepath.Join(source, e.Name())
		st, err := os.Lstat(path)
		if err != nil {
			continue
		}
		if st.Mode()&os.ModeSymlink == 0 {
			continue
		}
		dest, _ := linkDestination(path)
		if !withinSourceHomes(physicalPath(dest), homes...) {
			continue
		}
		plan.Actions = append(plan.Actions, ReflectAction{
			Kind: "reflect_unlink_skill", Path: path, SkillKey: NormalizeKey(e.Name()),
			Reason: "reflection removed",
		})
	}
}

// planRemoveMcp undoes the mcp half: servers synca wrote and that still carry
// its record go; anything else stays with a note.
func planRemoveMcp(plan *ReflectPlan, rec Reflection) {
	target := filepath.Join(rec.Target, ".mcp.json")
	existing, err := ReadMcpServers(AgentClaude, target)
	if err != nil {
		return
	}
	record, recordErr := loadMcpWritten()
	for _, name := range sortedKeys(existing) {
		if recordErr != nil {
			plan.Notes = append(plan.Notes, fmt.Sprintf("mcp: kept %s: synca cannot read its record", name))
			continue
		}
		h := record.hash(physicalPath(target), name)
		_, cur := mcpEntryHashAt(target, AgentClaude, name)
		if h == "" || h != cur {
			plan.Notes = append(plan.Notes, fmt.Sprintf("mcp: kept %s: synca has no unchanged record of writing it", name))
			continue
		}
		plan.Actions = append(plan.Actions, ReflectAction{
			Kind: "reflect_remove_mcp", Path: target, Server: name,
			seen: mcpEntryState(target, AgentClaude.String(), name),
		})
	}
}

// ApplyReflectPlan runs every action of a reflection plan. rec is updated
// with the files reflect created; the caller saves it.
func ApplyReflectPlan(plan *ReflectPlan, rec *Reflection) ([]string, error) {
	if plan.DryRun {
		return nil, errors.New("refusing to apply a dry-run plan")
	}
	unlock, err := lockWrites()
	if err != nil {
		return nil, err
	}
	defer unlock()
	plan.DryRun = false
	rec.Kinds = plan.Kinds
	mcpPlan := *plan
	mcpPlan.Actions = filterReflectActions(plan.Actions, "reflect_write_mcp", "reflect_remove_mcp")
	skillPlan := *plan
	skillPlan.Actions = filterReflectActions(plan.Actions, "reflect_link_skill", "reflect_relink_skill", "reflect_unlink_skill")
	instrPlan := *plan
	instrPlan.Actions = filterReflectActions(plan.Actions, "reflect_write_instructions", "reflect_remove_instructions")

	var log []string
	var failures []error
	if lines, err := applyReflectSkills(&skillPlan); err != nil {
		failures = append(failures, err)
		log = append(log, lines...)
	} else {
		log = append(log, lines...)
	}
	if lines, err := applyReflectMcp(&mcpPlan, rec); err != nil {
		failures = append(failures, err)
		log = append(log, lines...)
	} else {
		log = append(log, lines...)
	}
	if lines, err := applyReflectInstructions(&instrPlan, rec); err != nil {
		failures = append(failures, err)
		log = append(log, lines...)
	} else {
		log = append(log, lines...)
	}
	if plan.Hooks != nil && len(plan.Hooks.edits) > 0 {
		for _, e := range plan.Hooks.edits {
			if !e.existed {
				rec.addCreatedFile(e.path)
			}
		}
		lines, err := applyHooksPlanEdits(plan.Hooks)
		log = append(log, lines...)
		if err != nil {
			failures = append(failures, err)
		}
	}
	if len(failures) > 0 {
		return log, fmt.Errorf("%d reflect step(s) failed:\n%w", len(failures), errors.Join(failures...))
	}
	return log, nil
}

// ApplyReflectRemove undoes a reflection. It keeps every file the target had
// of its own and reports what stayed.
func ApplyReflectRemove(plan *ReflectPlan, rec *Reflection) ([]string, error) {
	if plan.DryRun {
		return nil, errors.New("refusing to apply a dry-run plan")
	}
	unlock, err := lockWrites()
	if err != nil {
		return nil, err
	}
	defer unlock()
	plan.DryRun = false
	var log []string
	var failures []error

	skillPlan := *plan
	skillPlan.Actions = filterReflectActions(plan.Actions, "reflect_unlink_skill")
	lines, err := applyReflectSkills(&skillPlan)
	log = append(log, lines...)
	if err != nil {
		failures = append(failures, err)
	}

	mcpPlan := *plan
	mcpPlan.Actions = filterReflectActions(plan.Actions, "reflect_remove_mcp")
	lines, err = applyReflectMcp(&mcpPlan, rec)
	log = append(log, lines...)
	if err != nil {
		failures = append(failures, err)
	}

	instrPlan := *plan
	instrPlan.Actions = filterReflectActions(plan.Actions, "reflect_remove_instructions")
	lines, err = applyReflectInstructions(&instrPlan, rec)
	log = append(log, lines...)
	if err != nil {
		failures = append(failures, err)
	}

	if plan.Hooks != nil && len(plan.Hooks.edits) > 0 {
		lines, err := applyHooksPlanEdits(plan.Hooks)
		log = append(log, lines...)
		if err != nil {
			failures = append(failures, err)
		}
	}

	// A file reflect created whole and that now holds nothing of the target's
	// own goes away with the reflection.
	for _, path := range rec.CreatedFiles {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		if !emptyShell(data) {
			log = append(log, "kept "+path+": it holds more than reflect wrote")
			continue
		}
		if err := os.Remove(path); err == nil {
			log = append(log, "removed "+path)
		}
	}
	if len(failures) > 0 {
		return log, fmt.Errorf("%d reflect step(s) failed:\n%w", len(failures), errors.Join(failures...))
	}
	return log, nil
}

func filterReflectActions(actions []ReflectAction, kinds ...string) []ReflectAction {
	var out []ReflectAction
	for _, a := range actions {
		for _, k := range kinds {
			if a.Kind == k {
				out = append(out, a)
				break
			}
		}
	}
	return out
}

// emptyShell reports whether a file reflect created holds nothing of the
// target's own: no text at all, or JSON that is null or only empty objects —
// an agent config left as {"mcpServers": {}} after its servers went.
func emptyShell(data []byte) bool {
	text := strings.TrimSpace(string(data))
	if text == "" || text == "null" {
		return true
	}
	var v any
	if err := json.Unmarshal([]byte(text), &v); err != nil {
		return false
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return false
	}
	if len(obj) == 0 {
		return true
	}
	if len(obj) == 1 {
		for _, inner := range obj {
			if m, isMap := inner.(map[string]any); isMap && len(m) == 0 {
				return true
			}
		}
	}
	return false
}
