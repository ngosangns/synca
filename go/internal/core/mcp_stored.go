package core

import (
	"maps"
	"slices"
)

// A blank env or header value for a server that already exists means "keep what
// is stored": the window prefills names without values. Removing one on purpose
// is --unset-env and --unset-header.

// keptValue names a blank that was filled from a config. It never holds the value.
type keptValue struct{ server, field, name string }

// keepStoredValues fills the blanks of each write with the stored value: the
// one in the file being written, or else in another config of the same scope.
// Only an entry of the same server counts, so a value never follows a server
// that became another address or program.
func keepStoredValues(plan *ManagePlan, payload *McpNormalized, scope Scope, cwd string) []keptValue {
	var kept []keptValue
	seen := map[keptValue]bool{}
	for i := range plan.Actions {
		a := &plan.Actions[i]
		if a.Kind != "upsert_mcp_hub" && a.Kind != "write_mcp_agent" {
			continue
		}
		target := agentPath{agentByName(a.Agent), a.Path}
		if a.Kind == "upsert_mcp_hub" {
			target = agentPath{AgentAgents, a.Hub}
		}
		norm := a.Mcp
		if norm == nil {
			norm = payload
		}
		if norm == nil {
			continue
		}
		sources := append([]agentPath{target}, McpConfigPaths(scope, cwd)...)
		filled := *norm
		filled.Env, filled.Headers = maps.Clone(norm.Env), maps.Clone(norm.Headers)
		changed := false
		fill := func(field string, values map[string]string, of func(*McpNormalized) map[string]string) {
			for _, name := range sortedKeys(values) {
				if values[name] != "" {
					continue
				}
				for _, src := range sources {
					entry, old := entryAt(src.Path, src.Agent, a.Server)
					if entry == nil || !sameMcpServer(norm, old) || of(old)[name] == "" {
						continue
					}
					values[name], changed = of(old)[name], true
					if k := (keptValue{a.Server, field, name}); !seen[k] {
						seen[k] = true
						kept = append(kept, k)
					}
					break
				}
			}
		}
		fill("env", filled.Env, func(n *McpNormalized) map[string]string { return n.Env })
		fill("header", filled.Headers, func(n *McpNormalized) map[string]string { return n.Headers })
		if changed {
			a.Mcp = &filled
		}
	}
	return kept
}

func wasKept(kept []keptValue, field, name string) bool {
	return slices.ContainsFunc(kept, func(k keptValue) bool { return k.field == field && k.name == name })
}

// dropUnset removes from an entry about to be written the values the caller
// asked to remove.
func dropUnset(entry map[string]any, norm *McpNormalized) {
	for field, names := range map[string][]string{"env": norm.UnsetEnv, "environment": norm.UnsetEnv, "headers": norm.UnsetHeaders} {
		if len(names) == 0 {
			continue
		}
		left := 0
		switch values := entry[field].(type) {
		case map[string]any:
			for _, name := range names {
				delete(values, name)
			}
			left = len(values)
		case map[string]string:
			values = maps.Clone(values)
			for _, name := range names {
				delete(values, name)
			}
			entry[field], left = values, len(values)
		default:
			continue
		}
		if left == 0 {
			delete(entry, field)
		}
	}
}
