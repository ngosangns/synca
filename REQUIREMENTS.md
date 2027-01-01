# synca — Requirements (locked 2026-10-02)

The agent list below was amended when Pi and OMP were dropped. Existing Pi and OMP directories are ignored and never deleted. The CLI list was amended for hooks and the v0.3.0 command surface.

**Amendment 2027-01-01 — `reflect`.** New command group `synca reflect <add|list|sync|remove>`: mirror one scope's skills, MCP servers, instructions and hooks into another folder on this machine (an agent bot folder, say) and keep it in sync from that source. The source stays canonical; target entries are a symlink into a source home, a server entry synca recorded in `<target>/.mcp.json`, a managed block in `<target>/AGENTS.md`, or hook groups in `<target>/.claude/settings.json`. Files the target already had are never silently overwritten — they are reported as conflicts, and only `--on-conflict keep-source` (with `--yes` off a TTY) replaces them, after a backup. Reflections are stored machine-local in `~/.synca/reflections.json`; `remove` undoes only what reflect wrote.

**Amendment 2027-01-02 — no duplicate loads.** An agent the providers table marks `universal` already reads the shared `.agents/skills` folder (among synca's agents: Cursor and OpenCode; ZCode too, whose row was corrected by observation). For a skill whose canonical copy lives in `.agents/skills`, synca therefore writes no link into those agents' own skill folders — a link there would load the skill twice. Skills whose canonical copy lives in `.synca/local/skills` still get those links, because the hub does not serve them. `doctor` reports existing duplicates: an agent loading a skill both from the shared folder and from its own folder, including agents synca does not manage.

## Goal
CLI (macOS arm64 first) to **browse and sync skills + MCP configs + hooks** across coding agents. The window is `synca-gpui` in `apps/synca-gpui`.

## Stack
- CLI: Go (`go/`: `internal/core` scan/sync/manage/update, `internal/cli` commands, `cmd/synca`)
- Binary name: `synca`

## Agents in scope (v1)
Grok Build, Devin, Kiro CLI, OpenCode, Claude Code (compat paths), Cursor (compat paths), plus the canonical `agents` hub.
Out of scope: crush, goose, omp, pi.

## Canonical paths
Each skill and MCP server has one home, chosen by origin. A remote skill (lock `sourceType` other than `local`) and a registry MCP server live in `.agents`. A folder install, `mcp add`, and the bundled `synca` skill live in `.synca/local`. Sync writes the other managed agents from that home. It does not copy a local item into `.agents`, or an installed item into `.synca/local`. An agent that only reads `.agents/skills` therefore does not see local skills. Project `.agents/` is added to `.git/info/exclude`. `.synca/local` stays committable. A tracked `.gitignore` is not edited.

- Local skills: `~/.synca/local/skills/<name>/` and `<git-root>/.synca/local/skills/<name>/`
- Installed skills: `~/.agents/skills/<name>/` and `<git-root>/.agents/skills/<name>/` (real directories)
- Local MCP: `~/.synca/local/mcp.json` and `<git-root>/.synca/local/mcp.json` (`{ "mcpServers": { ... } }`)
- Installed MCP: `~/.agents/mcp.json` and `<git-root>/.agents/mcp.json`
- Claude project writer: `<git-root>/.mcp.json` (translated copy, not a home)
- Hooks user hub: `~/.agents/hooks.json` (`{ "version": 1, "hooks": { ... } }`), scripts in `~/.agents/hooks/<id>/`; user scope only; written to Claude, Grok, Devin, and OpenCode (`~/.config/opencode/plugins/synca-hooks.js`, OpenCode 1.x). Design for Kiro, Cursor and project scope: `docs/plans/hooks-sync.md`. Hooks are not stored under `.synca/local`.

### Per-agent skill roots (read; write via symlink to the owning home when syncing)
**User:** `~/.grok/skills`, `~/.config/devin/skills`, `~/.kiro/skills`, `~/.config/opencode/skills`, `~/.claude/skills`, `~/.cursor/skills`
**Project:** `.grok/skills`, `.devin/skills`, `.kiro/skills`, `.opencode/skills`, `.claude/skills`, `.cursor/skills`

### Per-agent MCP configs (read/write adapters)
**User:** `~/.grok/config.toml` `[mcp_servers.<name>]`; `~/.config/devin/mcp_config.json`; `~/.kiro/settings/mcp.json`; `~/.config/opencode/opencode.json` key `mcp`; `~/.claude.json` `mcpServers`; `~/.cursor/mcp.json`
**Project:** `.mcp.json` (Claude); `.grok/config.toml`; `.kiro/settings/mcp.json`; project `opencode.json`; `.cursor/mcp.json`

## Inventory
Two scopes: **User** and **Project** (cwd → git root; if not a git repo, show a clear empty/error state).
Each scope lists Skills and MCP servers.

**Dedupe**
- Skill key: normalize(frontmatter `name` || folder name)
- MCP key: normalize(server name)
- Deep equality for conflict: skill = hash of SKILL.md (or dir); MCP = normalized `{transport, command|url}` ignoring secret env values and enable flags

**Detail:** which agents have it, real path (file/symlink→target), content mismatch flag, enabled if known.

## Sync behavior
### Skills
1. Copy a missing skill into the home its origin selects (`.agents/skills` when remote, `.synca/local/skills` otherwise).
2. Symlink each managed agent to that home. A real directory whose full tree matches the home is replaced with that symlink. Skip when the trees differ. A matching copy in the other home is removed. It is not replaced with a symlink.
3. Conflict (same name, different hash): stop; show summary; user chooses keep-source / keep-target / skip. Never silent overwrite.

### MCP
1. Upsert into the home the origin selects (`.agents/mcp.json` for a registry server, `.synca/local/mcp.json` otherwise), then write each managed agent, including project `.mcp.json` for Claude. A copy in the other home is removed.
2. Writers per agent format (TOML↔JSON↔OpenCode `mcp`; command string↔argv; type/transport; preserve existing env and header values on the target if the source lacks the key and it is the same server: same URL origin, or same package or program).
3. Support sync one / sync all missing / selected agents; dry-run preview.

### Hooks
1. Hub to agents only; never import an agent's hooks into the hub.
2. A hook runs code: a new or changed hook is written only after a person approves it (`synca hooks trust`, terminal only). Unapproved hooks are skipped and listed.
3. Edit shared settings files in place (only the `hooks` member), keep foreign hooks, back up, write atomically, never touch an unparseable file.

## CLI

The command and flag list is in the [README](README.md#usage). Rules:

- An unknown `--agents` name is an error; it never widens a command. `none` selects no agent.
- An unknown or malformed flag and an argument too many are usage errors (exit 2) in every command, before anything is written.
- `provider clear` removes only the skills synca owns and the MCP servers synca added; when ownership is unknown it keeps them and says so. Only `--all-mcp` removes every server.
- `hooks sync` never removes an entry it only adopted.
- `mcp update` exits non-zero when a server fails to update.

The bundled skill (`skills/synca`, embedded in the binary) ships read-only helpers `status.sh` and `plan.sh` and the side-effect-limited `hook-scaffold.sh`.

## Update
GitHub Releases `ngosangns/synca`, install under `~/.local/share/synca/bin/synca-X.Y.Z` + symlink `~/.local/bin/synca`. Asset: `synca-vX.Y.Z-darwin-arm64`. The updater requires the GitHub sha256 digest, does not downgrade, and does not replace any other path.

## Non-goals v1
In-app skill editor; running MCP servers; session tokens; background auto-sync; Windows/Linux (phase 2); crush/goose.

## Success criteria
1. `make build` in `go/` succeeds on darwin-arm64
2. `skills list` / `mcp list` show the real user skills and MCP servers on this machine
3. `sync skills --scope user --dry-run` prints planned symlink/copy actions
4. `update --check` hits GitHub API (graceful if no release yet)
5. README with install + usage
