package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"
)

// Lock files record where a skill came from. synca reads and writes the two
// files the skills CLI (npx skills) keeps, so the two tools see one history:
//
//	user scope     $XDG_STATE_HOME/skills/.skill-lock.json, else ~/.agents/.skill-lock.json (version 3)
//	project scope  <project root>/skills-lock.json (version 1)
//
// Fields synca does not know are kept byte for byte when it rewrites a file.
const (
	globalLockName  = ".skill-lock.json"
	projectLockName = "skills-lock.json"
	globalLockVer   = 3
	projectLockVer  = 1
)

// LockEntry is what the lock file records for one skill.
type LockEntry struct {
	Source     string `json:"source,omitempty"`
	SourceType string `json:"sourceType,omitempty"`
	SourceURL  string `json:"sourceUrl,omitempty"`
	Ref        string `json:"ref,omitempty"`
	SkillPath  string `json:"skillPath,omitempty"`
	// FolderHash is the Git tree id of the skill folder (user lock, skillFolderHash).
	FolderHash string `json:"skillFolderHash,omitempty"`
	// ComputedHash is the content hash of the folder (project lock, computedHash).
	ComputedHash string `json:"computedHash,omitempty"`
	PluginName   string `json:"pluginName,omitempty"`
}

// Remote reports whether the entry points at a place synca can fetch from.
func (e LockEntry) Remote() bool {
	return e.SourceType != "" && e.SourceType != "local"
}

// LockPath is the lock file for a scope, or "" when a project has no root.
func LockPath(scope Scope, cwd string) string {
	if scope == ScopeUser {
		if x := os.Getenv("XDG_STATE_HOME"); x != "" {
			return filepath.Join(x, "skills", globalLockName)
		}
		return filepath.Join(HomeDir(), ".agents", globalLockName)
	}
	if r := ProjectRoot(cwd); r != "" {
		return filepath.Join(r, projectLockName)
	}
	return ""
}

type lockFile struct {
	path   string
	was    fileText
	top    map[string]json.RawMessage
	skills map[string]json.RawMessage
}

func readLock(path string) (*lockFile, error) {
	lf := &lockFile{path: path, top: map[string]json.RawMessage{}, skills: map[string]json.RawMessage{}}
	was, err := readText(path)
	if err != nil {
		return nil, err
	}
	lf.was = was
	if !was.exists {
		return lf, nil
	}
	if err := json.Unmarshal(was.data, &lf.top); err != nil {
		return nil, fmt.Errorf("%s is not valid JSON: %w", path, err)
	}
	if raw, ok := lf.top["skills"]; ok {
		if err := json.Unmarshal(raw, &lf.skills); err != nil {
			return nil, fmt.Errorf("%s: skills is not an object: %w", path, err)
		}
	}
	return lf, nil
}

// ReadLock returns the entries keyed by NormalizeKey of the skill name. A
// missing or unreadable file gives an empty map: origin is then "local".
func ReadLock(scope Scope, cwd string) map[string]LockEntry {
	out := map[string]LockEntry{}
	path := LockPath(scope, cwd)
	if path == "" {
		return out
	}
	lf, err := readLock(path)
	if err != nil {
		return out
	}
	for name, raw := range lf.skills {
		var e LockEntry
		if json.Unmarshal(raw, &e) == nil {
			// The user lock keeps the login to update a private skill with, so
			// one written world-readable by an older version is closed here.
			if scope == ScopeUser && (e.Source != withoutLogin(e.Source) || e.SourceURL != withoutLogin(e.SourceURL)) {
				_ = os.Chmod(path, 0o600)
			}
			// Shown in lists and notes; older versions kept the login here.
			e.Source = withoutLogin(e.Source)
			out[NormalizeKey(name)] = e
		}
	}
	return out
}

func (lf *lockFile) version() int {
	if lf.path != "" && filepath.Base(lf.path) == projectLockName {
		return projectLockVer
	}
	return globalLockVer
}

// projectLockVersion is the version of the lock file at path: the one it has,
// else the one synca creates.
func projectLockVersion(path string) int {
	v := projectLockVer
	if lf, err := readLock(path); err == nil {
		_ = json.Unmarshal(lf.top["version"], &v)
	}
	return v
}

func (lf *lockFile) save() error {
	skills, err := json.Marshal(lf.skills)
	if err != nil {
		return err
	}
	// Map keys marshal sorted, which matches how both tools write the file.
	lf.top["skills"] = skills
	if _, ok := lf.top["version"]; !ok {
		v, _ := json.Marshal(lf.version())
		lf.top["version"] = v
	}
	if lf.version() == globalLockVer {
		if _, ok := lf.top["dismissed"]; !ok {
			lf.top["dismissed"] = json.RawMessage("{}")
		}
	}
	data, err := json.Marshal(lf.top)
	if err != nil {
		return err
	}
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, data, "", "  "); err != nil {
		return err
	}
	if lf.version() == projectLockVer {
		pretty.WriteByte('\n')
	}
	// The skills CLI writes this file too. The user's may hold the login of a
	// Git URL, so it is private; the project's is committed and holds none.
	mode := os.FileMode(0o644)
	if lf.version() == globalLockVer {
		mode = 0o600
		// A rewrite keeps the mode the file has.
		if err := os.Chmod(lf.path, mode); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return atomicReplace(lf.path, pretty.Bytes(), mode, func() error { return lf.was.unchanged(lf.path) })
}

// findName returns the lock key whose normalized form is key.
func (lf *lockFile) findName(key string) (string, bool) {
	names := make([]string, 0, len(lf.skills))
	for n := range lf.skills {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if NormalizeKey(n) == key {
			return n, true
		}
	}
	return "", false
}

// RecordOrigin writes entry for the skill key. Unknown fields already on the
// entry are kept. installedAt stays from the first install.
func RecordOrigin(lockPath, key string, entry LockEntry) error {
	lf, err := readLock(lockPath)
	if err != nil {
		return err
	}
	name, found := lf.findName(key)
	if !found {
		name = key
	}
	fields := map[string]json.RawMessage{}
	if raw, ok := lf.skills[name]; ok {
		if err := json.Unmarshal(raw, &fields); err != nil {
			fields = map[string]json.RawMessage{}
		}
	}
	project := lf.version() == projectLockVer
	set := func(k, v string) {
		if v == "" {
			delete(fields, k)
			return
		}
		b, _ := json.Marshal(v)
		fields[k] = b
	}
	set("source", entry.Source)
	set("sourceType", entry.SourceType)
	set("sourceUrl", entry.SourceURL)
	set("ref", entry.Ref)
	set("skillPath", entry.SkillPath)
	set("pluginName", entry.PluginName)
	if project {
		// A commit the skills CLI recorded names the old content.
		var old string
		_ = json.Unmarshal(fields["computedHash"], &old)
		if old != entry.ComputedHash {
			delete(fields, "commit")
		}
		set("computedHash", entry.ComputedHash)
		delete(fields, "skillFolderHash")
	} else {
		set("skillFolderHash", entry.FolderHash)
		now, _ := json.Marshal(nowUTC())
		if _, ok := fields["installedAt"]; !ok {
			fields["installedAt"] = now
		}
		fields["updatedAt"] = now
	}
	raw, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	lf.skills[name] = raw
	return lf.save()
}

// ForgetOrigin removes the skill from the lock file. A skill that is not there
// is not an error and does not rewrite the file.
func ForgetOrigin(lockPath, key string) (bool, error) {
	lf, err := readLock(lockPath)
	if err != nil {
		return false, err
	}
	name, found := lf.findName(key)
	if !found {
		return false, nil
	}
	delete(lf.skills, name)
	return true, lf.save()
}

// ComputeFolderHash is the content hash the skills CLI keeps in a project lock.
// The lock's version picks the algorithm, so both tools agree about one file.
func ComputeFolderHash(dir string, version int) (string, error) {
	if version >= 2 {
		return folderHashV2(dir)
	}
	files, err := filesForV1(dir)
	if err != nil {
		return "", err
	}
	// Version 1 orders paths the way JavaScript's localeCompare does.
	order := collate.New(language.Und)
	sort.SliceStable(files, func(i, j int) bool { return order.CompareString(files[i].rel, files[j].rel) < 0 })
	return hashV1(files), nil
}

// folderUnchanged reports whether dir still is what the lock recorded. synca up
// to 0.10.0 ordered version 1 paths by bytes and wrote that into version 2
// files too, so such an entry is not an update.
func folderUnchanged(dir string, version int, recorded string) (bool, error) {
	cur, err := ComputeFolderHash(dir, version)
	if err != nil || cur == recorded {
		return err == nil, err
	}
	files, err := filesForV1(dir)
	if err != nil {
		return false, err
	}
	sort.Slice(files, func(i, j int) bool { return files[i].rel < files[j].rel })
	return hashV1(files) == recorded, nil
}

type hashedFile struct {
	rel  string
	data []byte
}

func hashV1(files []hashedFile) string {
	h := sha256.New()
	for _, f := range files {
		h.Write([]byte(f.rel))
		h.Write(f.data)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// filesForV1 lists the regular files, without .git and node_modules.
func filesForV1(dir string) ([]hashedFile, error) {
	var files []hashedFile
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		files = append(files, hashedFile{filepath.ToSlash(rel), data})
		return nil
	})
	return files, err
}

// folderHashV2 leaves out what an install does not copy, follows links that
// stay in the skill, and reads CRLF text as LF.
func folderHashV2(dir string) (string, error) {
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	var files []hashedFile
	var walk func(path, prefix string, above []string) error
	walk = func(path, prefix string, above []string) error {
		real, err := filepath.EvalSymlinks(path)
		if err != nil {
			return err
		}
		if slices.Contains(above, real) {
			return nil
		}
		above = append(above, real)
		entries, err := os.ReadDir(path)
		if err != nil {
			return err
		}
		for _, e := range entries {
			name, full := e.Name(), filepath.Join(path, e.Name())
			isDir := e.IsDir()
			if name == "metadata.json" {
				continue
			}
			if e.Type()&fs.ModeSymlink != 0 {
				target, err := filepath.EvalSymlinks(full)
				if err != nil {
					continue
				}
				rel, err := filepath.Rel(root, target)
				if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) ||
					slices.ContainsFunc(strings.Split(rel, string(filepath.Separator)), func(s string) bool { return strings.EqualFold(s, ".git") }) {
					continue
				}
				st, err := os.Stat(target)
				if err != nil {
					return err
				}
				isDir = st.IsDir()
			} else if !isDir && !e.Type().IsRegular() {
				continue
			}
			if isDir {
				if name == ".git" || name == "__pycache__" || name == "__pypackages__" {
					continue
				}
				if err := walk(full, prefix+name+"/", above); err != nil {
					return err
				}
				continue
			}
			data, err := os.ReadFile(full)
			if err != nil {
				return err
			}
			if bytes.IndexByte(data, 0) < 0 {
				data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
			}
			files = append(files, hashedFile{prefix + name, data})
		}
		return nil
	}
	if err := walk(root, "", nil); err != nil {
		return "", err
	}
	sort.Slice(files, func(i, j int) bool { return files[i].rel < files[j].rel })
	h := sha256.New()
	for _, f := range files {
		fmt.Fprintf(h, "%s\x00%d\x00", f.rel, len(f.data))
		h.Write(f.data)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func isTreeID(s string) bool {
	if len(s) != 40 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil && strings.ToLower(s) == s
}
