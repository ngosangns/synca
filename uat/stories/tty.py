"""Flows that only exist on a real terminal: approvals, confirmations, choosers."""

from harness import CANARY, story

LOCAL = ".synca/local/skills"


def add_hook(s, hook="greet", command="echo hello", *extra):
    s.path(".claude").mkdir(exist_ok=True)  # an installed agent to write to
    s.run("hooks", "add", hook, "--event", "PreToolUse", "--command", command, "--tools", "shell", *extra)


@story
def hook_approval(s):
    s.path(".claude").mkdir()
    s.path(".config/opencode").mkdir(parents=True)
    s.run("hooks", "list", "--json")
    s.run("hooks", "add", "greet", "--event", "PreToolUse", "--command", "echo hello", "--tools", "shell",
          "--timeout", "5", "--description", "say hi", "--agents", "claude,grok,devin,opencode",
          "--exclude-agents", "devin", "--on-failure", "continue", "--dry-run", "--json")
    s.check(not s.path(".agents/hooks.json").exists(), "add dry-run wrote")
    add_hook(s)
    s.run("hooks", "add", "greet", "--event", "Stop", "--command", "echo x", code=8)
    s.run("hooks", "add", "bad id", "--event", "Stop", "--command", "x", "--dry-run")
    s.run("hooks", "add", "bad", "--event", "Nope", "--command", "x", code=2)
    s.run("sync", "hooks", "--dry-run", "--json")
    s.run("sync", "hooks")
    s.run("sync", "hooks", "--strict", code=7)
    s.check("echo hello" not in (s.read(".claude/settings.json") if s.path(".claude/settings.json").exists() else ""),
            "unapproved hook was written")
    s.run("hooks", "trust", "greet", code=6)
    s.run("hooks", "trust", "greet", "--yes", code=2)
    s.tty(["hooks", "trust", "greet"], [("approve it: ", "no\r")], code=6)
    s.run("sync", "hooks", "--strict", code=7)
    s.tty(["hooks", "trust", "greet"], [("approve it: ", "yes\r")])
    s.run("hooks", "sync", "--dry-run", "--agents", "claude", "--on-conflict", "skip", "--json")
    s.run("sync", "hooks", "--yes", "--strict")
    for rel in (".claude/settings.json", ".config/opencode/plugins/synca-hooks.js"):
        s.check("echo hello" in s.read(rel), rel + " has the hook")
    listed = s.run("hooks", "list", "--agents", "claude", "--json").out
    s.check('"trusted": true' in listed, "listed as trusted")
    s.run("hooks", "list")
    s.run("hooks", "sync", "--yes")
    s.run("sync", "hooks", "--agents", "claude", "--on-conflict", "keep-source", "--yes")
    s.run("hooks", "list", "--agents", "claude")
    s.run("hooks", "untrust", "greet", "--json")
    s.run("hooks", "sync")
    s.check("echo hello" in s.read(".claude/settings.json"), "written entries stay after untrust")
    s.run("hooks", "remove", "greet", "--dry-run", "--json")
    s.run("hooks", "remove", "greet")
    s.run("hooks", "remove", "greet", code=3)
    s.run("sync", "hooks")
    s.check("echo hello" not in s.read(".claude/settings.json"), "removed hook deleted by sync")
    s.run("hooks", "untrust", "greet")


@story
def hook_approval_covers_what_was_shown(s):
    add_hook(s)

    def swap():
        add_hook(s, "greet", "echo swapped", "--force")
        return "yes\r"

    s.tty(["hooks", "trust", "greet"], [("approve it: ", swap)], code=5)
    s.run("hooks", "sync", "--strict", code=7)


@story
def hook_scripts_and_hidden_characters(s):
    s.path(".claude").mkdir()
    s.write(".agents/hooks/run/do.sh", "#!/bin/sh\necho one\n", 0o755)
    add_hook(s, "run", "sh {{hook_dir}}/do.sh")
    shown = s.tty(["hooks", "trust", "run"], [("approve it: ", "yes\r")])
    s.check("do.sh" in shown, "prompt lists the script")
    s.run("sync", "hooks", "--strict")
    s.write(".agents/hooks/run/do.sh", "#!/bin/sh\necho two\n", 0o755)
    s.run("sync", "hooks", "--strict", code=7)
    add_hook(s, "sneaky", "echo safe\r\x1b[2Krm -rf /tmp/x")
    shown = s.tty(["hooks", "trust", "sneaky"], [("approve it: ", "no\r")], code=6)
    s.check("\x1b[2K" not in shown, "an escape sequence reached the terminal")


@story
def hooks_keep_user_entries(s):
    s.write(".claude/settings.json", '{"model": "x", "hooks": {"Stop": [{"hooks": [{"type": "command", "command": "echo mine"}]}]}}')
    add_hook(s)
    s.tty(["hooks", "trust", "greet"], [("approve it: ", "yes\r")])
    s.run("sync", "all", "--no-registry", "--strict", "--json")
    doc = s.read(".claude/settings.json")
    s.check("echo mine" in doc and '"model"' in doc and "echo hello" in doc, "own hooks kept: " + doc)
    s.check(list(s.path(".local/state/synca/hooks/backups").rglob("*settings*")), "backup made")
    s.run("sync", "all", "--no-registry", "--no-hooks")


@story
def purge_prompt(s):
    s.skill(LOCAL, "demo")
    out = s.tty(["skills", "remove", "demo", "--purge"], [("> ", "\r")])
    s.check("cancelled" in out and s.path(LOCAL + "/demo").exists(), "empty answer cancels")
    s.tty(["skills", "remove", "demo", "--purge"], [("> ", "wrong\r")])
    s.check(s.path(LOCAL + "/demo").exists(), "wrong name cancels")
    s.tty(["skills", "remove", "demo", "--purge"], [("> ", "demo\r")])
    s.check(not s.path(LOCAL + "/demo").exists(), "typed name purges")


@story
def conflict_chooser(s):
    s.skill(LOCAL, "demo", "canonical")
    s.skill(".claude/skills", "demo", "claude edit")
    s.tty(["sync", "skills", "--no-registry"], [("> ", "\r")])
    s.check("claude edit" in s.read(".claude/skills/demo/SKILL.md"), "enter skips")
    s.tty(["sync", "skills", "--no-registry"], [("> ", "zzz\r")], code=2)
    s.tty(["sync", "skills", "--no-registry"], [("> ", "a\r")])
    s.check("canonical" in s.read(".claude/skills/demo/SKILL.md"), "[a] keep-source")
    s.run("mcp", "add", "files", "--command", "/bin/echo", "--env", "K=" + CANARY, "--agents", "claude")
    s.write(".claude.json", s.read(".claude.json").replace("/bin/echo", "/bin/cat"))
    s.tty(["sync", "mcp"], [("> ", "b\r")])
    s.check("/bin/cat" in s.read(".synca/local/mcp.json"), "[b] keep-target")
