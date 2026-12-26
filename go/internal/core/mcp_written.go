package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"
	"github.com/ngosangns/synca/go/internal/logx"
)

// synca records every MCP entry it adds to an agent config, so that
// `provider clear` can tell its own entries from the user's. An entry counts as
// synca's when synca created it and nobody else has changed it since: the
// record holds a hash of the whole entry, never its values.
//
// The record is machine-local: ~/.local/state/synca/mcp-written.json.

type mcpWritten struct {
	Version int                          `json:"version"`
	Files   map[string]map[string]string `json:"files"`
}

func mcpWrittenPath() string {
	return filepath.Join(HomeDir(), ".local", "state", "synca", "mcp-written.json")
}

func loadMcpWritten() (*mcpWritten, error) {
	w := &mcpWritten{Version: 1, Files: map[string]map[string]string{}}
	data, err := os.ReadFile(mcpWrittenPath())
	if errors.Is(err, fs.ErrNotExist) {
		return w, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, w); err != nil {
		return nil, fmt.Errorf("%s is not valid JSON: %w", mcpWrittenPath(), err)
	}
	if w.Files == nil {
		w.Files = map[string]map[string]string{}
	}
	return w, nil
}

func (w *mcpWritten) save() error {
	data, err := json.MarshalIndent(w, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(mcpWrittenPath(), append(data, '\n'), 0o600)
}

func (w *mcpWritten) set(path, name, hash string) {
	key := physicalPath(path)
	if hash == "" {
		delete(w.Files[key], name)
		if len(w.Files[key]) == 0 {
			delete(w.Files, key)
		}
		return
	}
	if w.Files[key] == nil {
		w.Files[key] = map[string]string{}
	}
	w.Files[key][name] = hash
}

func (w *mcpWritten) hash(path, name string) string {
	return w.Files[physicalPath(path)][name]
}

// mcpTableKey is the key of the server table in an agent's config.
func mcpTableKey(agent AgentKind) string {
	switch agent {
	case AgentGrok:
		return "mcp_servers"
	case AgentOpenCode:
		return "mcp"
	}
	return "mcpServers"
}

// readMcpTable reads an agent config and its server table. A missing or empty
// file has neither.
func readMcpTable(path string, agent AgentKind) (root, servers map[string]any, was fileText, err error) {
	if agent == AgentGrok {
		if was, err = readText(path); err != nil {
			return nil, nil, was, err
		}
		if _, err := toml.Decode(string(was.data), &root); err != nil {
			return nil, nil, was, fmt.Errorf("%s: %w", path, err)
		}
	} else if root, was, err = readJSONObject(path); err != nil {
		return nil, nil, was, err
	}
	servers, _ = root[mcpTableKey(agent)].(map[string]any)
	return root, servers, was, nil
}

func mcpEntryHash(entry any) string {
	data, err := json.Marshal(entry)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// mcpEntryHashAt is the hash of server's entry in path, or "" when it is absent.
func mcpEntryHashAt(path string, agent AgentKind, server string) (name, hash string) {
	_, servers, _, err := readMcpTable(path, agent)
	if err != nil {
		return server, ""
	}
	name = entryName(servers, server)
	if entry, ok := servers[name]; ok {
		return name, mcpEntryHash(entry)
	}
	return name, ""
}

// dropStaleMcpRecord runs before synca writes an entry. A record that does not
// match what is there is out of date: the person changed or removed what synca
// wrote. It has to go before the write, because the write can give the entry
// the recorded content again, and a run killed before noteMcpWrite would then
// leave `provider clear` deleting what replaced the person's entry. In doubt
// the entry is kept, so a record that cannot be dropped stops the write.
func dropStaleMcpRecord(path, name, before string) error {
	w, err := loadMcpWritten()
	if err != nil {
		// Without a readable record `provider clear` takes nothing.
		logx.Warn("mcp record not read", "err", err)
		return nil
	}
	if recorded := w.hash(path, name); recorded == "" || recorded == before {
		return nil
	}
	w.set(path, name, "")
	if err := w.save(); err != nil {
		return fmt.Errorf("update %s: %w", mcpWrittenPath(), err)
	}
	return nil
}

// noteMcpWrite updates the record after synca wrote server into an agent config.
// before is the hash of the entry that was there, "" for none. The config is
// already written, so a failure here only means the entry is later kept.
func noteMcpWrite(path string, agent AgentKind, server, before string) {
	w, err := loadMcpWritten()
	if err != nil {
		logx.Warn("mcp record not updated", "err", err)
		return
	}
	name, after := mcpEntryHashAt(path, agent, server)
	recorded := w.hash(path, name)
	if before != "" && before != recorded {
		// The user's own entry, or one of synca's that they changed.
		after = ""
	}
	if after == recorded {
		return
	}
	w.set(path, name, after)
	if err := w.save(); err != nil {
		logx.Warn("mcp record not updated", "err", err)
	}
}

// forgetMcpWrite drops the record of a server synca removed from a config.
func forgetMcpWrite(path, server string) {
	w, err := loadMcpWritten()
	if err != nil {
		logx.Warn("mcp record not updated", "err", err)
		return
	}
	changed := false
	for name := range w.Files[physicalPath(path)] {
		if NormalizeKey(name) == NormalizeKey(server) {
			w.set(path, name, "")
			changed = true
		}
	}
	if changed {
		if err := w.save(); err != nil {
			logx.Warn("mcp record not updated", "err", err)
		}
	}
}
