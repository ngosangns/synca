# UAT

User-level checks of the real CLI and the real window. Nothing here reads or writes your home: every run builds a temporary `HOME` and `TMPDIR`, stubs `gh` and `defaults`, and points the proxy variables at a closed port. skills.sh, the GitHub tree API and the MCP registry are one fake server on localhost.

## CLI

```bash
python3 -B uat/run.py                 # everything
python3 -B uat/run.py --only hook     # stories whose name contains "hook"
```

- Stories are in `stories/`: `local.py` (skills, mcp, sync, doctor, providers, rejected `--agents` names, errors, parallel writers), `registry.py` (registry search, install, update, restore, Git sources, `update`), `tty.py` (approvals and prompts on a real pseudo-terminal), `upgrade.py` (state written by the newest release tag, read by this build).
- Each story leaves `<name>.cast` (asciicast v2, `asciinema play`) and `<name>.log` in the results folder.
- A full run fails unless every command and every flag in `synca schema --json` was used.
- Every output is checked for a canary secret and for panics.

## Window

```bash
python3 -B uat/gui.py
```

Run it with `python3 -B uat/gui.py` or, with a recorded report, `task uat:window`; `task uat` does the same for the CLI. Besides every screen it applies plans (also twice, and one that fails), installs from a folder, removes with cancel and confirm, runs Sync all, changes scope during a preview, and opens an empty and a full home at 360, 768 and 1280 points in both themes.

Builds `synca-gpui` with `--features devtools`, starts it without taking the foreground, and drives it over its Dev socket. It saves a screenshot of every screen and an `index.html` to page through them, and fails unless every dev command the window publishes was used. It needs a macOS desktop and access to the `ns-gpui` repository.

## Not covered

- Choosing a folder or a workspace in the window: both open a macOS panel.
- Keyboard only is checked for shortcuts and Escape, not for reaching every control with Tab.
- A successful `synca update`: the release URL is fixed, so only the refusal and offline paths run here. The download path is covered by `go/internal/updater` tests with a fake transport.
- Real agents reading the files synca writes.
- Linux and Windows.
