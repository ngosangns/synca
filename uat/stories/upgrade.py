"""State written by the released version must keep working after an upgrade."""

from harness import CANARY, story


@story
def upgrade_from_previous_release(s):
    old = s.old_binary
    s.check(old is not None, "no previous release to upgrade from")
    source = s.skill("src", "demo")
    s.skill(".claude/skills", "mine", "my own")
    s.run("skills", "install", str(source), binary=old)
    s.run("mcp", "add", "files", "--command", "/bin/echo", "--env", "TOKEN=" + CANARY, binary=old)
    s.run("skills", "install", "uat/skills@pdf", binary=old)
    s.run("hooks", "add", "greet", "--event", "PreToolUse", "--command", "echo hello", "--tools", "shell", binary=old)
    s.run("skill", "install", binary=old)
    import os
    saved = s.binary
    s.binary = old
    try:
        s.tty(["hooks", "trust", "greet"], [("approve it: ", "yes\r")])
    finally:
        s.binary = saved
    s.run("sync", "hooks", binary=old)

    s.check('"trusted": true' in s.run("hooks", "list", "--json").out, "approval survives the upgrade")
    s.run("sync", "hooks", "--strict")
    keys = [x["key"] for x in s.run("skills", "list", "--json").json()]
    s.check({"demo", "mine", "pdf"} <= set(keys), "old skills listed: %s" % keys)
    s.check("files" in s.run("mcp", "list", "--json").out, "old server listed")
    s.fake.rev = 2
    s.run("skills", "update")
    s.check("rev 2" in s.read(".agents/skills/pdf/SKILL.md"), "old lock file still drives update")
    s.run("sync", "all")
    s.run("sync", "all")
    s.check("my own" in s.read(".claude/skills/mine/SKILL.md"), "own skill kept")
    plan = s.run("sync", "all", "--dry-run", "--json").json()
    s.check(not plan.get("conflicts"), "upgrade left no conflicts: %s" % plan.get("conflicts"))
    s.run("skill", "check", code=8 if s.bundled_skill_changed else 0)
    # Releases before 0.8.0 recorded nothing, so their MCP servers are kept.
    released = s.run("version", binary=old).out.split()[-1]
    if tuple(int(n) for n in released.split(".")) < (0, 8, 0):
        out = s.run("provider", "clear", "claude", "--yes").out
        s.check('kept: mcp server "files"' in out, "unrecorded server kept: " + out)
        s.check("files" in s.read(".claude.json"), "server still there")
