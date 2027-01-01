package core

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// DriftIssue is an agent skill copy that is a real directory and whose
// content differs from the canonical skill.
type DriftIssue struct {
	Agent     string `json:"agent"`
	Skill     string `json:"skill"`
	Path      string `json:"path"`
	Canonical string `json:"canonical"`
	Differs   bool   `json:"differs"`
}

// LinkIssue is a dangling symlink or a canonical skill with no link in an
// agent directory that exists.
type LinkIssue struct {
	Agent  string `json:"agent"`
	Skill  string `json:"skill"`
	Path   string `json:"path"`
	Target string `json:"target,omitempty"`
}

// McpIssue is an MCP server that differs between the hub and an agent config.
type McpIssue struct {
	Agent  string `json:"agent"`
	Server string `json:"server"`
	Path   string `json:"path"`
	Hub    string `json:"hub,omitempty"`
	Reason string `json:"reason"`
}

// DuplicateIssue is a skill an agent loads twice because it reads the shared
// .agents/skills folder and its own skills folder also holds the same skill.
type DuplicateIssue struct {
	Agent  string `json:"agent"`
	Skill  string `json:"skill"`
	Path   string `json:"path"`
	Hub    string `json:"hub"`
	Reason string `json:"reason"`
}

// DoctorReport is the read-only result of Doctor. Empty slices are empty, not null.
type DoctorReport struct {
	OK         bool             `json:"ok"`
	Scope      string           `json:"scope"`
	Drift      []DriftIssue     `json:"drift"`
	Dangling   []LinkIssue      `json:"dangling"`
	Missing    []LinkIssue      `json:"missing"`
	Duplicates []DuplicateIssue `json:"duplicates"`
	MCP        []McpIssue       `json:"mcp"`
}

// Doctor compares canonical skills and the MCP hub with each agent.
// It does not write. Pi and OMP directories are not inspected.
func Doctor(scope Scope, cwd string, filters ...[]AgentKind) (*DoctorReport, error) {
	if scope == ScopeProject && ProjectRoot(cwd) == "" {
		return nil, fmt.Errorf("no project root for project scope")
	}
	report := &DoctorReport{
		Scope:      scope.String(),
		Drift:      []DriftIssue{},
		Dangling:   []LinkIssue{},
		Missing:    []LinkIssue{},
		Duplicates: []DuplicateIssue{},
		MCP:        []McpIssue{},
	}
	skills := ScanSkills(scope, cwd)
	canonByKey := map[string]SkillPresence{}
	homeByKey := map[string]string{}
	for _, skill := range skills {
		home := SkillOriginalDir(scope, cwd, skillIsRemote(skill.Origin))
		homeByKey[skill.Key] = home
		for _, p := range skill.Presence {
			if pathsEqual(filepath.Dir(p.Path), home) {
				canonByKey[skill.Key] = p
			}
		}
	}
	for _, skill := range skills {
		canon, hasCanon := canonByKey[skill.Key]
		home := homeByKey[skill.Key]
		for _, p := range skill.Presence {
			if p.ContentHash == HashDangling || (p.IsSymlink && isDanglingLink(p.Path)) {
				report.Dangling = append(report.Dangling, LinkIssue{
					Agent:  p.Agent,
					Skill:  skill.Key,
					Path:   p.Path,
					Target: linkTarget(p),
				})
				continue
			}
			if pathsEqual(filepath.Dir(p.Path), home) || p.IsSymlink || !hasCanon {
				continue
			}
			if canon.ContentHash == HashDangling || canon.ContentHash == "" || canon.ContentHash == "missing" {
				continue
			}
			if p.ContentHash != canon.ContentHash {
				report.Drift = append(report.Drift, DriftIssue{
					Agent:     p.Agent,
					Skill:     skill.Key,
					Path:      p.Path,
					Canonical: canon.Path,
					Differs:   true,
				})
			}
		}
	}
	readers := hubReaders()
	hub := InstalledSkillsDir(scope, cwd)
	for _, skill := range skills {
		canon, ok := canonByKey[skill.Key]
		if !ok || canon.ContentHash == HashDangling || canon.ContentHash == "missing" {
			continue
		}
		presentRoot := map[string]bool{}
		for _, p := range skill.Presence {
			presentRoot[filepath.Clean(filepath.Dir(p.Path))] = true
		}
		home := homeByKey[skill.Key]
		foreign := SkillOriginalDir(scope, cwd, !skillIsRemote(skill.Origin))
		for _, root := range SkillRoots(scope, cwd) {
			if pathsEqual(root.Path, home) || pathsEqual(root.Path, foreign) || presentRoot[filepath.Clean(root.Path)] {
				continue
			}
			// A hub reader loads a hub skill without a link in its own folder;
			// that link missing is not an issue.
			if readers[root.Agent] && pathsEqual(home, hub) {
				continue
			}
			if rootAliasesCanonical(root.Path, home) {
				continue
			}
			st, err := os.Stat(root.Path)
			if err != nil || !st.IsDir() {
				continue
			}
			report.Missing = append(report.Missing, LinkIssue{
				Agent: root.Agent.String(),
				Skill: skill.Key,
				Path:  filepath.Join(root.Path, skill.Key),
			})
		}
	}
	report.Duplicates = duplicateIssues(scope, cwd)
	report.MCP = doctorMCP(scope, cwd)
	if len(filters) > 0 && filters[0] != nil {
		allowed := func(name string) bool {
			return name == AgentAgents.String() || agentNameIn(name, filters[0])
		}
		drift := report.Drift[:0]
		for _, item := range report.Drift {
			if allowed(item.Agent) {
				drift = append(drift, item)
			}
		}
		report.Drift = drift
		dangling := report.Dangling[:0]
		for _, item := range report.Dangling {
			if allowed(item.Agent) {
				dangling = append(dangling, item)
			}
		}
		report.Dangling = dangling
		missing := report.Missing[:0]
		for _, item := range report.Missing {
			if allowed(item.Agent) {
				missing = append(missing, item)
			}
		}
		report.Missing = missing
		duplicates := report.Duplicates[:0]
		for _, item := range report.Duplicates {
			if allowed(item.Agent) {
				duplicates = append(duplicates, item)
			}
		}
		report.Duplicates = duplicates
		mcp := report.MCP[:0]
		for _, item := range report.MCP {
			if allowed(item.Agent) {
				mcp = append(mcp, item)
			}
		}
		report.MCP = mcp
	}
	sort.Slice(report.Drift, func(i, j int) bool {
		if report.Drift[i].Agent != report.Drift[j].Agent {
			return report.Drift[i].Agent < report.Drift[j].Agent
		}
		return report.Drift[i].Skill < report.Drift[j].Skill
	})
	sort.Slice(report.Dangling, func(i, j int) bool {
		if report.Dangling[i].Agent != report.Dangling[j].Agent {
			return report.Dangling[i].Agent < report.Dangling[j].Agent
		}
		return report.Dangling[i].Path < report.Dangling[j].Path
	})
	sort.Slice(report.Missing, func(i, j int) bool {
		if report.Missing[i].Agent != report.Missing[j].Agent {
			return report.Missing[i].Agent < report.Missing[j].Agent
		}
		return report.Missing[i].Skill < report.Missing[j].Skill
	})
	sort.Slice(report.Duplicates, func(i, j int) bool {
		if report.Duplicates[i].Agent != report.Duplicates[j].Agent {
			return report.Duplicates[i].Agent < report.Duplicates[j].Agent
		}
		return report.Duplicates[i].Path < report.Duplicates[j].Path
	})
	sort.Slice(report.MCP, func(i, j int) bool {
		if report.MCP[i].Agent != report.MCP[j].Agent {
			return report.MCP[i].Agent < report.MCP[j].Agent
		}
		if report.MCP[i].Server != report.MCP[j].Server {
			return report.MCP[i].Server < report.MCP[j].Server
		}
		return report.MCP[i].Reason < report.MCP[j].Reason
	})
	report.OK = len(report.Drift) == 0 && len(report.Dangling) == 0 && len(report.Missing) == 0 && len(report.Duplicates) == 0 && len(report.MCP) == 0
	return report, nil
}

// underPath reports whether child is dir or lives inside it.
func underPath(child, dir string) bool {
	child, dir = filepath.Clean(child), filepath.Clean(dir)
	if child == dir {
		return true
	}
	return strings.HasPrefix(child, dir+string(filepath.Separator))
}

// duplicateIssues reports skills an agent loads twice: the agent reads the
// shared .agents/skills folder and its own skills folder also holds the same
// skill (a link into the folder, or a copy of one of its skills). This covers
// agents synca does not manage, like ZCode, whose folder nothing else scans.
func duplicateIssues(scope Scope, cwd string) []DuplicateIssue {
	hub := InstalledSkillsDir(scope, cwd)
	if hub == "" {
		return []DuplicateIssue{}
	}
	doc, err := ListProviders(scope, cwd)
	if err != nil {
		return []DuplicateIssue{}
	}
	hubNames := map[string]bool{}
	if entries, err := os.ReadDir(hub); err == nil {
		for _, e := range entries {
			hubNames[e.Name()] = true
		}
	}
	hubReal := physicalPath(hub)
	var issues []DuplicateIssue
	for _, p := range doc.Providers {
		if !p.Universal || p.Path == nil || pathsEqual(*p.Path, hub) {
			continue
		}
		entries, err := os.ReadDir(*p.Path)
		if err != nil {
			continue
		}
		agent := p.ID
		if p.SyncaAgent != nil {
			agent = *p.SyncaAgent
		}
		for _, e := range entries {
			if isSyncaTemp(e.Name()) || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			path := filepath.Join(*p.Path, e.Name())
			if _, err := os.Stat(filepath.Join(path, "SKILL.md")); err != nil {
				continue
			}
			if e.Type()&os.ModeSymlink != 0 {
				if dest, ok := linkDestination(path); ok && underPath(physicalPath(dest), hubReal) {
					issues = append(issues, DuplicateIssue{
						Agent: agent, Skill: e.Name(), Path: path, Hub: hub,
						Reason: "links a skill in the shared folder the agent already reads",
					})
				}
				continue
			}
			if hubNames[e.Name()] {
				reason := "copies a skill in the shared folder the agent already reads (content differs)"
				if sameTree(path, filepath.Join(hub, e.Name())) {
					reason = "copies a skill in the shared folder the agent already reads"
				}
				issues = append(issues, DuplicateIssue{
					Agent: agent, Skill: e.Name(), Path: path, Hub: hub, Reason: reason,
				})
			}
		}
	}
	if issues == nil {
		return []DuplicateIssue{}
	}
	return issues
}

func linkTarget(p SkillPresence) string {
	if p.SymlinkTarget == nil {
		return ""
	}
	return *p.SymlinkTarget
}

func readHub(path string, issues *[]McpIssue) map[string]McpNormalized {
	out := map[string]McpNormalized{}
	st, err := os.Stat(path)
	if err != nil || st.IsDir() {
		return out
	}
	servers, err := ReadMcpServers(AgentAgents, path)
	if err != nil {
		*issues = append(*issues, McpIssue{
			Agent: AgentAgents.String(), Server: "", Path: path, Reason: "unreadable",
		})
		return out
	}
	return servers
}

func doctorMCP(scope Scope, cwd string) []McpIssue {
	var issues []McpIssue
	installedPath := InstalledMcpPath(scope, cwd)
	localPath := LocalMcpPath(scope, cwd)
	installed := readHub(installedPath, &issues)
	local := readHub(localPath, &issues)
	hubOf := map[string]string{}
	normOf := map[string]McpNormalized{}
	for name, norm := range local {
		hubOf[name] = localPath
		normOf[name] = norm
	}
	for name, norm := range installed {
		hubOf[name] = installedPath
		normOf[name] = norm
	}
	for _, root := range McpConfigPaths(scope, cwd) {
		if pathsEqual(root.Path, installedPath) || pathsEqual(root.Path, localPath) {
			continue
		}
		st, err := os.Stat(root.Path)
		if err != nil || st.IsDir() {
			continue
		}
		servers, err := ReadMcpServers(root.Agent, root.Path)
		if err != nil {
			issues = append(issues, McpIssue{
				Agent: root.Agent.String(), Path: root.Path, Reason: "unreadable",
			})
			continue
		}
		seen := map[string]bool{}
		for name, norm := range servers {
			seen[name] = true
			h, ok := normOf[name]
			if !ok {
				issues = append(issues, McpIssue{
					Agent: root.Agent.String(), Server: name, Path: root.Path, Reason: "only in agent",
				})
				continue
			}
			if McpFingerprint(&norm) != McpFingerprint(&h) {
				issues = append(issues, McpIssue{
					Agent: root.Agent.String(), Server: name, Path: root.Path, Hub: hubOf[name], Reason: "differs",
				})
			}
		}
		for name := range normOf {
			if seen[name] {
				continue
			}
			issues = append(issues, McpIssue{
				Agent: root.Agent.String(), Server: name, Path: root.Path, Hub: hubOf[name], Reason: "missing from agent",
			})
		}
	}
	if issues == nil {
		return []McpIssue{}
	}
	return issues
}

func agentNameIn(name string, filter []AgentKind) bool {
	for _, agent := range filter {
		if agent.String() == name {
			return true
		}
	}
	return false
}
