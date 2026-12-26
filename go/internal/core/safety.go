package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// The rules in this file answer one question: can synca remove what is at a
// path without losing anything? Every removal or replacement of something a
// person could have written goes through them. When the answer is no, the
// entry is kept, unless the user chose a conflict policy, and then it is copied
// to the backup directory first.

// safeName reports whether a skill or server key is a single path component, so
// joining it to a directory cannot leave that directory.
func safeName(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, "/\\\x00") && !strings.HasPrefix(s, ".synca-")
}

// treeManifest describes every entry under dir: type, content hash, owner
// execute bit and link target. dir itself may be a symlink.
func treeManifest(dir string) (map[string]string, error) {
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", dir)
	}
	out := map[string]string{}
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == root {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			// A link that leaves the tree is compared by where it lands, so a
			// relative one equals the absolute form a copy gives it.
			if !inTreeLink(root, p, target) {
				target = linkTo(p, target)
			}
			out[rel] = "link:" + target
		case d.IsDir():
			out[rel] = "dir"
		case d.Type().IsRegular():
			info, err := d.Info()
			if err != nil {
				return err
			}
			hash, err := HashFile(p)
			if err != nil {
				return err
			}
			out[rel] = fmt.Sprintf("file:%s:%t", hash, info.Mode()&0o100 != 0)
		default:
			out[rel] = "special"
		}
		return nil
	})
	return out, err
}

// sameTree reports whether two directories hold exactly the same entries. Any
// read error means "not the same".
func sameTree(a, b string) bool {
	ma, ea := treeManifest(a)
	mb, eb := treeManifest(b)
	if ea != nil || eb != nil || len(ma) != len(mb) {
		return false
	}
	for k, v := range ma {
		if mb[k] != v || v == "special" {
			return false
		}
	}
	return true
}

// entryState describes what is at path itself: where a link points, or every
// entry of a folder. It is "" when that cannot be read.
func entryState(path string) string {
	if target, err := os.Readlink(path); err == nil {
		return "link:" + target
	}
	manifest, err := treeManifest(path)
	if err != nil {
		return ""
	}
	data, err := json.Marshal(manifest) // map keys are sorted
	if err != nil {
		return ""
	}
	return "tree:" + bytesHash(data)
}

// sameFile reports whether two paths reach the same file or directory.
func sameFile(a, b string) bool {
	sa, ea := os.Stat(a)
	sb, eb := os.Stat(b)
	return ea == nil && eb == nil && os.SameFile(sa, sb)
}

// within reports whether the resolved path p is dir or lies inside it.
func within(p, dir string) bool {
	rp, ep := filepath.EvalSymlinks(p)
	rd, ed := filepath.EvalSymlinks(dir)
	if ep != nil || ed != nil {
		return false
	}
	return rp == rd || strings.HasPrefix(rp, rd+string(filepath.Separator))
}

// dependsOn reports whether path reaches its content through entry: removing
// entry would leave path dead. Each hop of the link chain is checked.
func dependsOn(path, entry string) bool {
	at := physicalPath(entry)
	for i := 0; i < 40; i++ {
		p := physicalPath(path)
		if p == at || strings.HasPrefix(p, at+string(filepath.Separator)) {
			return true
		}
		dest, ok := linkDestination(path)
		if !ok {
			return false
		}
		path = dest
	}
	return false
}

// directLink reports whether a link to dest names target itself, not a detour
// that reaches the same content.
func directLink(dest, target string) bool {
	return dest == filepath.Clean(target) || physicalPath(dest) == physicalPath(target)
}

// neededBy returns a skill entry that is reached through path, or "". Removing
// path would break it.
func neededBy(scope Scope, cwd, path string) string {
	self := physicalPath(path)
	for _, root := range SkillRoots(scope, cwd) {
		entries, err := os.ReadDir(root.Path)
		if err != nil {
			continue
		}
		for _, e := range entries {
			p := filepath.Join(root.Path, e.Name())
			// A link a killed run had set aside is nobody's.
			if isSyncaTemp(e.Name()) {
				continue
			}
			if physicalPath(p) != self && e.Type()&fs.ModeSymlink != 0 && dependsOn(p, path) {
				return p
			}
		}
	}
	return ""
}

func linkDestination(link string) (string, bool) {
	tgt, err := os.Readlink(link)
	if err != nil {
		return "", false
	}
	if !filepath.IsAbs(tgt) {
		tgt = filepath.Join(filepath.Dir(link), tgt)
	}
	return filepath.Clean(tgt), true
}

// linkReplaceable reports whether the symlink can be repointed at target with
// nothing lost: it is dead, it already reaches target, or what it points at is
// identical to compare. Where a link points is not enough: the folder behind it
// can hold another skill.
func linkReplaceable(link, target, compare string) bool {
	dest, ok := linkDestination(link)
	if !ok {
		return false
	}
	return isDanglingLink(link) || canonSame(dest, target) || sameTree(dest, compare)
}

// redundantDir reports whether the real directory dir is a second copy of
// compare and not the same directory reached by another name.
func redundantDir(dir, compare string) bool {
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || sameFile(dir, compare) || within(compare, dir) {
		return false
	}
	return sameTree(dir, compare)
}

// movable reports whether dir can become a link to a copy of source: it is
// either another copy identical to source, or source itself when every entry
// survives the copy.
func movable(dir, source string) bool {
	if !pathsEqual(dir, source) {
		return redundantDir(dir, source)
	}
	m, err := treeManifest(dir)
	if err != nil {
		return false
	}
	// The copy drops special files only.
	for _, v := range m {
		if v == "special" {
			return false
		}
	}
	return true
}

// linkTo is the absolute destination of the link at path.
func linkTo(path, target string) string {
	if filepath.IsAbs(target) {
		return filepath.Clean(target)
	}
	return filepath.Join(filepath.Dir(path), target)
}

// inTreeLink reports whether a relative link at path stays inside root, so it
// means the same thing in a copy of the tree.
func inTreeLink(root, path, target string) bool {
	if filepath.IsAbs(target) {
		return false
	}
	rel, err := filepath.Rel(root, filepath.Join(filepath.Dir(path), target))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// step is called before each change to the file system. Tests replace it with a
// panic to stop a run there, the way a killed process would stop.
var step = func() {}

// stepsThroughLink reports whether the target of the link at path goes on past
// another link. inTreeLink reads ".." as text, but after a link it means the
// folder above what that link reaches, which can be outside the tree. The last
// component may be a link: it is checked on its own.
func stepsThroughLink(path, target string) bool {
	at := filepath.Dir(path)
	parts := strings.Split(filepath.ToSlash(target), "/")
	for _, part := range parts[:len(parts)-1] {
		at = filepath.Join(at, part)
		if st, err := os.Lstat(at); err == nil && st.Mode()&os.ModeSymlink != 0 {
			return true
		}
	}
	return false
}

// SyncaStateDir holds synca's machine-local state.
func SyncaStateDir() string { return filepath.Join(HomeDir(), ".local", "state", "synca") }

// backupTree copies a file or directory to the backup directory before synca
// replaces it. A symlink has no content of its own and a missing path nothing
// to save.
func backupTree(path string) (string, error) {
	st, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return "", nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	stamp := time.Now().UTC().Format("20060102T150405.000000000Z")
	dest := filepath.Join(SyncaStateDir(), "backups", stamp, strings.TrimPrefix(abs, string(filepath.Separator)))
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return "", err
	}
	if st.IsDir() {
		if err := copyTree(path, dest, true); err != nil {
			return "", err
		}
		return dest, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return dest, os.WriteFile(dest, data, 0o600)
}

// lockWrites serializes synca processes that change files, so two runs (the
// window and a terminal, say) cannot drop each other's edits to one config.
// It must not be taken twice by one caller.
func lockWrites() (func(), error) {
	dir := SyncaStateDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "write.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}
