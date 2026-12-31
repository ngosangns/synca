package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
)

// HookAction is one step of a hooks plan. Kind is a snake_case tag:
// write_hook, update_hook, remove_hook, adopt_hook, skip_hook_same,
// keep_hook, skip_hook_unsupported, conflict_hook.
type HookAction struct {
	Kind   string      `json:"kind"`
	Hook   string      `json:"hook,omitempty"`
	Agent  string      `json:"agent,omitempty"`
	Path   string      `json:"path,omitempty"`
	Event  string      `json:"event,omitempty"`
	Reason string      `json:"reason,omitempty"`
	Lossy  []HookLossy `json:"lossy,omitempty"`
}

// HooksPlan is what `sync hooks` would do.
type HooksPlan struct {
	DryRun  bool         `json:"dryRun"`
	Scope   string       `json:"scope"`
	Actions []HookAction `json:"actions"`
	// Untrusted counts hooks that were skipped because no human approved them.
	Untrusted int `json:"untrusted"`

	edits []*hookFileEdit
	// basis is hooksBasis when the plan was made.
	basis string
}

// hooksBasis covers everything that decides which commands a plan writes: the
// hub, the approvals, and the content of each hook's scripts.
func hooksBasis(hub *HooksFile, trust *TrustStore) string {
	type hook struct {
		Hook  Hook
		Hash  string
		Trust TrustEntry
	}
	all := map[string]hook{}
	for id, h := range hub.Hooks {
		all[id] = hook{h, HookHash(id, h), trust.Trusted[trustKey(ScopeUser.String(), id)]}
	}
	data, _ := json.Marshal(all)
	return bytesHash(data)
}

// hookFileEdit is a computed, not yet applied, change to one agent file.
type hookFileEdit struct {
	agent      AgentKind
	path       string
	existed    bool
	preHash    string
	newData    []byte // nil with deleteFile false = lock-only change
	deleteFile bool
	own        bool
	fileHash   string
	lockSet    map[string]HookLockEntry
	lockDel    []string
}

func bytesHash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func readOptional(path string) ([]byte, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return data, true, nil
}

// PlanSyncHooks diffs the hub against the agent files. It never writes.
// Untrusted or changed-but-unapproved hooks are reported and skipped.
func PlanSyncHooks(filter []AgentKind, policy ConflictPolicy) (*HooksPlan, error) {
	hub, err := LoadHooksFile()
	if err != nil {
		return nil, err
	}
	trust, err := LoadTrust()
	if err != nil {
		return nil, err
	}
	lock, err := LoadHookLock()
	if err != nil {
		return nil, err
	}
	plan := &HooksPlan{Scope: ScopeUser.String(), Actions: []HookAction{}, basis: hooksBasis(hub, trust)}
	ids := make([]string, 0, len(hub.Hooks))
	for id := range hub.Hooks {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	untrusted := map[string]bool{}
	for _, ad := range hookAdapters() {
		if filter != nil && !agentIn(ad.agent, filter) {
			continue
		}
		var edit *hookFileEdit
		var err error
		switch {
		case ad.plugin:
			edit, err = planPluginFile(plan, ad, hub, ids, trust, lock, policy, untrusted)
		case ad.ownFile:
			edit, err = planOwnFile(plan, ad, hub, ids, trust, lock, policy, untrusted)
		default:
			edit, err = planSharedFile(plan, ad, hub, ids, trust, lock, policy, untrusted)
		}
		if err != nil {
			return nil, err
		}
		if edit != nil {
			plan.edits = append(plan.edits, edit)
		}
	}
	plan.Untrusted = len(untrusted)
	return plan, nil
}

// classify renders a hub hook for the adapter. It returns the rendered hook, or
// the action that explains why there is nothing to write.
func classify(plan *HooksPlan, ad hookAdapter, id string, h Hook, trust *TrustStore, untrusted map[string]bool) (rh *renderedHook, held bool) {
	if !h.HookEnabled() || !h.HookAppliesTo(ad.agent) {
		return nil, false
	}
	if !ad.present() {
		plan.Actions = append(plan.Actions, HookAction{Kind: "skip_hook_unsupported", Hook: id, Agent: ad.agent.String(), Reason: "agent_not_installed"})
		return nil, false
	}
	rendered, err := ad.render(id, h)
	if err != nil {
		plan.Actions = append(plan.Actions, HookAction{Kind: "skip_hook_unsupported", Hook: id, Agent: ad.agent.String(), Event: h.Event, Reason: err.Error()})
		return nil, false
	}
	if !trust.IsTrusted(ScopeUser.String(), id, HookHash(id, h)) {
		untrusted[id] = true
		plan.Actions = append(plan.Actions, HookAction{Kind: "conflict_hook", Hook: id, Agent: ad.agent.String(), Event: rendered.Event, Reason: "untrusted"})
		return nil, true
	}
	return rendered, false
}

func findItem(ev *hooksEvent, hash string) int {
	if ev == nil {
		return -1
	}
	for i, it := range ev.items {
		if compactHash(it) == hash {
			return i
		}
	}
	// A program that rewrites its settings may reorder the keys.
	for i, it := range ev.items {
		if reorderedHash(it) == hash {
			return i
		}
	}
	return -1
}

// reorderedHash is the hash of the group with its keys in the order synca writes
// them, or "" when it holds anything synca does not write.
func reorderedHash(raw []byte) string {
	var group hookGroupJSON
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&group) != nil {
		return ""
	}
	out, err := encodeJSON(group)
	if err != nil {
		return ""
	}
	return compactHash(out)
}

func firstCommand(raw []byte) string {
	var g struct {
		Hooks []struct {
			Command string `json:"command"`
		} `json:"hooks"`
	}
	if json.Unmarshal(raw, &g) != nil || len(g.Hooks) == 0 {
		return ""
	}
	return g.Hooks[0].Command
}

// findItemByCommand finds an entry that runs cmd and is not skip's.
func findItemByCommand(ev *hooksEvent, cmd string, skip func([]byte) bool) int {
	if ev == nil || cmd == "" {
		return -1
	}
	for i, it := range ev.items {
		if firstCommand(it) == cmd && !skip(it) {
			return i
		}
	}
	return -1
}

func itemMatcher(raw []byte) string {
	var g hookGroupJSON
	_ = json.Unmarshal(raw, &g)
	return g.Matcher
}

// hookClaims tells the entries of one synca hook from those of another: one
// script often serves several hooks, so the command alone does not.
type hookClaims struct {
	desired map[string]*renderedHook
	held    map[string]bool
	lock    map[string]HookLockEntry
	written map[string]HookLockEntry // what this plan records
	edited  map[string]bool          // hand-edited entries already given to a hook
}

// wanted reports that a hook other than id keeps the entry with this hash.
func (c hookClaims) wanted(id, event, hash string) bool {
	for other, rh := range c.desired {
		if other != id && rh.Event == event && rh.Hash == hash {
			return true
		}
	}
	for other, le := range c.lock {
		if other != id && c.held[other] && le.Event == event && le.EntryHash == hash {
			return true
		}
	}
	return false
}

// owner is the lock entry of another hook for an entry synca itself added.
func (c hookClaims) owner(id, event, hash string) (HookLockEntry, bool) {
	for _, entries := range []map[string]HookLockEntry{c.written, c.lock} {
		for other, le := range entries {
			if other != id && !le.Adopted && le.Event == event && le.EntryHash == hash {
				return le, true
			}
		}
	}
	return HookLockEntry{}, false
}

// notOf reports that an entry of event is not hook id's edited by hand: it is
// exactly another hook's, or has the matcher of another hook with the command.
func (c hookClaims) notOf(id, event, cmd string) func([]byte) bool {
	return func(it []byte) bool {
		hash, plain := compactHash(it), reorderedHash(it)
		if c.edited[event+" "+hash] {
			return true
		}
		for _, entries := range []map[string]HookLockEntry{c.written, c.lock} {
			for other, le := range entries {
				if other != id && le.Event == event && (le.EntryHash == hash || le.EntryHash == plain) {
					return true
				}
			}
		}
		for other, rh := range c.desired {
			if other != id && rh.Event == event && (rh.Hash == hash || rh.Hash == plain) {
				return true
			}
		}
		matcher := itemMatcher(it)
		if mine := c.desired[id]; mine != nil && itemMatcher(mine.Group) == matcher {
			return false
		}
		if le, ok := c.lock[id]; ok && le.Matcher != nil && *le.Matcher == matcher {
			return false
		}
		// A matcher no hook has was edited by hand: the entry may be this one.
		for other, rh := range c.desired {
			if other != id && rh.Event == event && firstCommand(rh.Group) == cmd && itemMatcher(rh.Group) == matcher {
				return true
			}
		}
		for other, le := range c.lock {
			if other != id && le.Event == event && le.Command == cmd && le.Matcher != nil && *le.Matcher == matcher {
				return true
			}
		}
		return false
	}
}

// lockEntry records the rendered hook.
func lockEntry(rh *renderedHook) HookLockEntry {
	matcher := itemMatcher(rh.Group)
	return HookLockEntry{Event: rh.Event, EntryHash: rh.Hash, Command: firstCommand(rh.Group), Matcher: &matcher}
}

func removeItem(doc *hooksDoc, event string, idx int, createdEvent bool) {
	ev := doc.find(event)
	if ev == nil || idx < 0 || idx >= len(ev.items) {
		return
	}
	ev.items = append(ev.items[:idx], ev.items[idx+1:]...)
	if len(ev.items) == 0 && createdEvent {
		doc.drop(event)
	}
}

func planSharedFile(plan *HooksPlan, ad hookAdapter, hub *HooksFile, ids []string, trust *TrustStore, lock *HookLock, policy ConflictPolicy, untrusted map[string]bool) (*hookFileEdit, error) {
	path := ad.path()
	agent := ad.agent.String()
	lf := lock.Files[path]
	var lockEntries map[string]HookLockEntry
	if lf != nil {
		lockEntries = lf.Entries
	}

	desired := map[string]*renderedHook{}
	held := map[string]bool{}
	for _, id := range ids {
		rh, isHeld := classify(plan, ad, id, hub.Hooks[id], trust, untrusted)
		if rh != nil {
			desired[id] = rh
		}
		if isHeld {
			held[id] = true
		}
	}
	if len(desired) == 0 && len(lockEntries) == 0 {
		return nil, nil
	}

	data, existed, err := readOptional(path)
	if err != nil {
		return nil, err
	}
	sh, err := readSharedHooks(data)
	if err != nil {
		plan.Actions = append(plan.Actions, HookAction{Kind: "conflict_hook", Agent: agent, Path: path, Reason: "parse_error: " + err.Error() + " (the file is left untouched)"})
		return nil, nil
	}
	doc := sh.doc
	edit := &hookFileEdit{agent: ad.agent, path: path, existed: existed, preHash: bytesHash(data), lockSet: map[string]HookLockEntry{}}
	changed := false

	claims := hookClaims{desired: desired, held: held, lock: lockEntries, written: edit.lockSet, edited: map[string]bool{}}

	order := make([]string, 0, len(desired))
	for _, id := range ids {
		if desired[id] != nil {
			order = append(order, id)
		}
	}
	for _, id := range order {
		rh := desired[id]
		le, inLock := lockEntries[id]
		act := HookAction{Hook: id, Agent: agent, Path: path, Event: rh.Event, Lossy: rh.Lossy}
		ev := doc.find(rh.Event)
		same := findItem(ev, rh.Hash)
		write := func(kind string) {
			if ev == nil {
				ev = &hooksEvent{name: rh.Event}
				doc.events = append(doc.events, ev)
				entry := lockEntry(rh)
				entry.CreatedEvent = true
				edit.lockSet[id] = entry
			} else {
				edit.lockSet[id] = lockEntry(rh)
			}
			ev.items = append(ev.items, append([]byte(nil), rh.Group...))
			act.Kind = kind
			changed = true
		}
		// adopt records an entry that is already in the file. One another hook
		// added is synca's, and shared.
		adopt := func() HookLockEntry {
			entry := lockEntry(rh)
			entry.Adopted = true
			if owner, ok := claims.owner(id, rh.Event, rh.Hash); ok {
				entry.Adopted, entry.CreatedEvent = false, owner.CreatedEvent
			}
			return entry
		}
		switch {
		case inLock && le.EntryHash == rh.Hash && le.Event == rh.Event:
			mod := findItemByCommand(ev, le.Command, claims.notOf(id, rh.Event, le.Command))
			switch {
			case same >= 0:
				act.Kind = "skip_hook_same"
			case mod < 0:
				write("write_hook")
				act.Reason = "missing_from_file"
			case policy == ConflictKeepSource:
				// Edited by hand: a second copy would run beside it.
				ev.items[mod] = append([]byte(nil), rh.Group...)
				entry := lockEntry(rh)
				entry.CreatedEvent = le.CreatedEvent
				edit.lockSet[id] = entry
				act.Kind = "update_hook"
				act.Reason = "keep-source"
				changed = true
			default:
				claims.edited[rh.Event+" "+compactHash(ev.items[mod])] = true
				act.Kind = "conflict_hook"
				act.Reason = "modified_externally"
			}
		case inLock:
			oldEv := doc.find(le.Event)
			oldIdx := findItem(oldEv, le.EntryHash)
			switch {
			case same >= 0:
				entry := adopt()
				act.Kind = "adopt_hook"
				// The entry this hook had before would go on running.
				if oldIdx >= 0 && !le.Adopted && !claims.wanted(id, le.Event, le.EntryHash) {
					if le.Event == rh.Event {
						entry.CreatedEvent = entry.CreatedEvent || le.CreatedEvent
					}
					removeItem(doc, le.Event, oldIdx, le.CreatedEvent)
					act.Kind = "update_hook"
					changed = true
				}
				edit.lockSet[id] = entry
			case oldIdx >= 0 && le.Adopted:
				write("write_hook")
				act.Reason = "kept_old_entry_synca_did_not_add"
			case oldIdx >= 0 && claims.wanted(id, le.Event, le.EntryHash):
				write("write_hook")
			case oldIdx >= 0 && le.Event == rh.Event:
				oldEv.items[oldIdx] = append([]byte(nil), rh.Group...)
				entry := lockEntry(rh)
				entry.CreatedEvent = le.CreatedEvent
				edit.lockSet[id] = entry
				act.Kind = "update_hook"
				changed = true
			case oldIdx >= 0:
				removeItem(doc, le.Event, oldIdx, le.CreatedEvent)
				ev = doc.find(rh.Event)
				write("update_hook")
			default:
				if mod := findItemByCommand(oldEv, le.Command, claims.notOf(id, le.Event, le.Command)); mod >= 0 {
					if policy == ConflictKeepSource {
						oldEv.items[mod] = append([]byte(nil), rh.Group...)
						entry := lockEntry(rh)
						entry.CreatedEvent = le.CreatedEvent
						edit.lockSet[id] = entry
						act.Kind = "update_hook"
						act.Reason = "keep-source"
						changed = true
					} else {
						claims.edited[le.Event+" "+compactHash(oldEv.items[mod])] = true
						act.Kind = "conflict_hook"
						act.Reason = "modified_externally"
					}
				} else {
					write("write_hook")
					act.Reason = "missing_from_file"
				}
			}
		default:
			if same >= 0 {
				edit.lockSet[id] = adopt()
				act.Kind = "adopt_hook"
			} else {
				write("write_hook")
			}
		}
		plan.Actions = append(plan.Actions, act)
	}

	staleIDs := make([]string, 0)
	for id := range lockEntries {
		if desired[id] == nil && !held[id] {
			staleIDs = append(staleIDs, id)
		}
	}
	sort.Strings(staleIDs)
	for _, id := range staleIDs {
		le := lockEntries[id]
		act := HookAction{Kind: "remove_hook", Hook: id, Agent: agent, Path: path, Event: le.Event}
		ev := doc.find(le.Event)
		switch idx := findItem(ev, le.EntryHash); {
		case idx < 0 && findItemByCommand(ev, le.Command, claims.notOf(id, le.Event, le.Command)) >= 0:
			// Edited by hand since: it is the person's now.
			act.Kind = "keep_hook"
			act.Reason = "modified_externally"
		case idx < 0:
			act.Reason = "already_absent"
		case le.Adopted:
			act.Kind = "keep_hook"
			act.Reason = "synca_did_not_add_it"
		case claims.wanted(id, le.Event, le.EntryHash):
			act.Kind = "keep_hook"
			act.Reason = "shared_with_another_hook"
		default:
			removeItem(doc, le.Event, idx, le.CreatedEvent)
			changed = true
		}
		edit.lockDel = append(edit.lockDel, id)
		plan.Actions = append(plan.Actions, act)
	}

	if changed {
		out, err := sh.spliceHooks(doc)
		if err != nil {
			return nil, fmt.Errorf("%s: %v", path, err)
		}
		edit.newData = out
	}
	if !changed && len(edit.lockSet) == 0 && len(edit.lockDel) == 0 {
		return nil, nil
	}
	return edit, nil
}

func planOwnFile(plan *HooksPlan, ad hookAdapter, hub *HooksFile, ids []string, trust *TrustStore, lock *HookLock, policy ConflictPolicy, untrusted map[string]bool) (*hookFileEdit, error) {
	path := ad.path()
	agent := ad.agent.String()
	lf := lock.Files[path]
	var lockEntries map[string]HookLockEntry
	var lockFileHash string
	if lf != nil {
		lockEntries = lf.Entries
		lockFileHash = lf.FileHash
	}
	desired := map[string]*renderedHook{}
	held := map[string]bool{}
	for _, id := range ids {
		rh, isHeld := classify(plan, ad, id, hub.Hooks[id], trust, untrusted)
		if rh != nil {
			desired[id] = rh
		}
		if isHeld {
			held[id] = true
		}
	}
	if len(desired) == 0 && len(lockEntries) == 0 {
		return nil, nil
	}
	data, existed, err := readOptional(path)
	if err != nil {
		return nil, err
	}

	// Carry over the previously written group of a held (changed, unapproved) hook.
	var oldDoc *hooksDoc
	if existed {
		sh, err := readSharedHooks(data)
		if err != nil {
			plan.Actions = append(plan.Actions, HookAction{Kind: "conflict_hook", Agent: agent, Path: path, Reason: "parse_error: " + err.Error() + " (the file is left untouched)"})
			return nil, nil
		}
		oldDoc = sh.doc
	}
	newDoc := &hooksDoc{}
	place := func(event string, group []byte) {
		ev := newDoc.find(event)
		if ev == nil {
			ev = &hooksEvent{name: event}
			newDoc.events = append(newDoc.events, ev)
		}
		ev.items = append(ev.items, group)
	}
	type placed struct {
		id    string
		entry HookLockEntry
	}
	var finalEntries []placed
	for _, id := range ids {
		switch {
		case desired[id] != nil:
			rh := desired[id]
			place(rh.Event, rh.Group)
			finalEntries = append(finalEntries, placed{id, lockEntry(rh)})
		case held[id]:
			if le, ok := lockEntries[id]; ok && oldDoc != nil {
				if idx := findItem(oldDoc.find(le.Event), le.EntryHash); idx >= 0 {
					place(le.Event, oldDoc.find(le.Event).items[idx])
					finalEntries = append(finalEntries, placed{id, le})
				}
			}
		}
	}
	sort.SliceStable(newDoc.events, func(i, j int) bool { return eventRank(newDoc.events[i].name) < eventRank(newDoc.events[j].name) })

	var newData []byte
	if len(newDoc.events) > 0 {
		val, err := buildHooksValue(newDoc, "  ", "  ")
		if err != nil {
			return nil, err
		}
		newData = append(append([]byte("{\n  \"hooks\": "), val...), '\n', '}', '\n')
	}

	edit := &hookFileEdit{agent: ad.agent, path: path, existed: existed, preHash: bytesHash(data), own: true, lockSet: map[string]HookLockEntry{}}
	// Hand-edited file: refuse unless it already equals what we would write.
	if existed && !bytesEqual(data, newData) && lockFileHash != bytesHash(data) {
		if policy != ConflictKeepSource {
			plan.Actions = append(plan.Actions, HookAction{Kind: "conflict_hook", Agent: agent, Path: path, Reason: "modified_externally"})
			return nil, nil
		}
	}

	for _, p := range finalEntries {
		edit.lockSet[p.id] = p.entry
	}
	for _, id := range ids {
		rh := desired[id]
		if rh == nil {
			continue
		}
		le, inLock := lockEntries[id]
		act := HookAction{Hook: id, Agent: agent, Path: path, Event: rh.Event, Lossy: rh.Lossy}
		switch {
		case inLock && le.EntryHash == rh.Hash && le.Event == rh.Event && existed:
			act.Kind = "skip_hook_same"
		case inLock:
			act.Kind = "update_hook"
		default:
			act.Kind = "write_hook"
		}
		plan.Actions = append(plan.Actions, act)
	}
	var stale []string
	for id := range lockEntries {
		if desired[id] == nil && !held[id] {
			stale = append(stale, id)
		}
	}
	sort.Strings(stale)
	for _, id := range stale {
		plan.Actions = append(plan.Actions, HookAction{Kind: "remove_hook", Hook: id, Agent: agent, Path: path, Event: lockEntries[id].Event})
	}
	for id := range lockEntries {
		if _, kept := edit.lockSet[id]; !kept {
			edit.lockDel = append(edit.lockDel, id)
		}
	}
	sort.Strings(edit.lockDel)

	switch {
	case newData == nil:
		edit.deleteFile = existed
	case !bytesEqual(data, newData):
		edit.newData = newData
		edit.fileHash = bytesHash(newData)
	default:
		edit.fileHash = bytesHash(newData)
	}
	if newData == nil {
		edit.fileHash = ""
	}
	if existed == (newData != nil) && bytesEqual(data, newData) && sameEntries(lockEntries, edit.lockSet) && lockFileHash == edit.fileHash {
		return nil, nil
	}
	return edit, nil
}

func bytesEqual(a, b []byte) bool { return string(a) == string(b) }

func sameEntries(a, b map[string]HookLockEntry) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		w, ok := b[k]
		if !ok || w.EntryHash != v.EntryHash || w.Event != v.Event {
			return false
		}
	}
	return true
}

func eventRank(name string) int {
	for i, e := range hookEvents {
		if e == name {
			return i
		}
	}
	return len(hookEvents)
}

// ApplyHooksPlan writes the computed edits: re-check the file, back it up, write
// atomically, then update the lock. It returns one log line per file.
func ApplyHooksPlan(plan *HooksPlan) ([]string, error) {
	var log []string
	if len(plan.edits) == 0 {
		return log, nil
	}
	unlock, err := lockWrites()
	if err != nil {
		return nil, err
	}
	defer unlock()
	// The plan was made before the write lock. A hook whose approval was
	// withdrawn since must not be written.
	hub, err := LoadHooksFile()
	if err != nil {
		return nil, err
	}
	trust, err := LoadTrust()
	if err != nil {
		return nil, err
	}
	if hooksBasis(hub, trust) != plan.basis {
		return nil, errors.New("the hooks or their approvals changed after the plan was made; nothing was written, run again")
	}
	return applyHooksPlanEdits(plan)
}

// applyHooksPlanEdits writes a hooks plan's edits without the hub basis check.
// Reflect plans and applies its target file in one operation, so there is no
// basis to re-verify; the per-file preHash check still guards every write. The
// caller holds the write lock.
func applyHooksPlanEdits(plan *HooksPlan) ([]string, error) {
	var log []string
	lock, err := LoadHookLock()
	if err != nil {
		return nil, err
	}
	var firstErr error
	for _, e := range plan.edits {
		cur, existed, err := readOptional(e.path)
		if err != nil {
			firstErr = firstError(firstErr, err)
			log = append(log, fmt.Sprintf("failed %s: %v", e.path, err))
			continue
		}
		if bytesHash(cur) != e.preHash || existed != e.existed {
			firstErr = firstError(firstErr, fmt.Errorf("%s changed while synca was planning (file_changed_during_apply); run again", e.path))
			log = append(log, fmt.Sprintf("skipped %s: file_changed_during_apply", e.path))
			continue
		}
		if e.newData != nil || e.deleteFile {
			if bak, err := backupHookFile(e.path); err != nil {
				firstErr = firstError(firstErr, err)
				log = append(log, fmt.Sprintf("failed %s: backup: %v", e.path, err))
				continue
			} else if bak != "" {
				log = append(log, "backup "+bak)
			}
		}
		switch {
		case e.deleteFile:
			step()
			if err := (fileText{cur, existed}).unchanged(e.path); err != nil {
				firstErr = firstError(firstErr, err)
				log = append(log, fmt.Sprintf("failed %s: %v", e.path, err))
				continue
			}
			if err := os.Remove(e.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				firstErr = firstError(firstErr, err)
				log = append(log, fmt.Sprintf("failed %s: %v", e.path, err))
				continue
			}
			log = append(log, "removed "+e.path)
		case e.newData != nil:
			lock.Pending = &hookPending{Path: e.path, FileHash: e.fileHash, Entries: e.lockSet}
			if err := lock.save(); err != nil {
				firstErr = firstError(firstErr, err)
				log = append(log, fmt.Sprintf("failed %s: save the lock: %v", e.path, err))
				continue
			}
			if err := atomicReplace(e.path, e.newData, 0o644, func() error { return (fileText{cur, existed}).unchanged(e.path) }); err != nil {
				firstErr = firstError(firstErr, err)
				log = append(log, fmt.Sprintf("failed %s: %v", e.path, err))
				continue
			}
			log = append(log, "wrote "+e.path)
		}
		lf := lock.file(e.path)
		for id, le := range e.lockSet {
			lf.Entries[id] = le
		}
		for _, id := range e.lockDel {
			delete(lf.Entries, id)
		}
		if e.own {
			lf.FileHash = e.fileHash
		}
		if len(lf.Entries) == 0 {
			delete(lock.Files, e.path)
		}
		lock.Pending = nil
		if err := lock.save(); err != nil {
			firstErr = firstError(firstErr, err)
			log = append(log, fmt.Sprintf("failed to save the lock: %v", err))
		}
	}
	return log, firstErr
}

func firstError(cur, next error) error {
	if cur != nil {
		return cur
	}
	return next
}
