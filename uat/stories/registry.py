"""Flows that talk to skills.sh, the GitHub tree API and the MCP registry."""

import platform

from harness import CANARY, story

TOKEN = {"SKILLS_API_TOKEN": CANARY}


@story
def skills_search_browse_info(s):
    s.check("pdf" in s.run("skills", "search", "pdf", "--owner", "uat", "--limit", "5", "--json").out, "search")
    s.run("skills", "search", "pdf")
    s.run("skills", "browse", "--view", "hot", "--page", "0", "--json")
    s.run("skills", "browse")
    s.run("skills", "browse", "--source", "uat/skills", code=7)
    s.run("skills", "browse", "--source", "uat/skills", env=TOKEN)
    s.run("skills", "official", code=7)
    s.run("skills", "official", "--json", env=TOKEN)
    s.run("skills", "official", env=TOKEN)
    s.run("skills", "info", "uat/skills/pdf", "--contents", "--json")
    s.run("skills", "info", "uat/skills/pdf")
    s.run("skills", "info", "uat/skills/pdf", env=TOKEN)
    s.run("skills", "audit", "uat/skills/pdf", "--json", env=TOKEN)
    s.run("skills", "audit", "uat/skills/nobody", env=TOKEN)
    s.run("skills", "info", "uat/skills/absent", code=3)


@story
def registry_errors(s):
    for query in ("boom", "junk"):
        s.run("skills", "search", query, code=3)
    s.check("7" in s.run("skills", "search", "ratelimit", code=3).err, "retry-after shown")
    s.check(s.run("skills", "search", "boom", "--json", code=3).json()["error"]["code"], "json error")
    dead = {"SKILLS_API_URL": "http://127.0.0.1:9", "MCP_REGISTRY_URL": "http://127.0.0.1:9"}
    s.run("skills", "search", "pdf", env=dead, code=3)
    s.run("mcp", "search", "files", env=dead, code=3)
    s.run("skills", "search", "a", code=2)
    s.run("skills", "browse", "--view", "weekly", code=2)
    s.run("skills", "info", "nonsense", code=2)


@story
def remote_skill_install_update_restore(s):
    s.run("skills", "install", "uat/skills@pdf", "--json")
    s.check("rev 1" in s.read(".agents/skills/pdf/SKILL.md"), "installed from the registry")
    s.run("skills", "update", "--dry-run", "--json")
    s.fake.rev = 2
    s.run("skills", "update", "pdf", "--dry-run")
    s.check("rev 1" in s.read(".agents/skills/pdf/SKILL.md"), "dry-run does not update")
    s.run("skills", "update", "--agents", "claude", "--scope", "user")
    s.check("rev 2" in s.read(".agents/skills/pdf/SKILL.md"), "updated")
    import shutil
    shutil.rmtree(s.path(".agents/skills/pdf"))
    s.run("skills", "restore", "--dry-run", "--json")
    s.run("skills", "restore", "--agents", "claude", "--scope", "user")
    s.check(s.path(".agents/skills/pdf/SKILL.md").exists(), "restored")
    shutil.rmtree(s.path(".agents/skills/pdf"))
    s.run("sync", "all", "--update")
    s.check(s.path(".agents/skills/pdf/SKILL.md").exists(), "sync all restores")
    s.run("skills", "remove", "pdf", "--purge", "--yes")
    s.run("skills", "restore")
    s.check(not s.path(".agents/skills/pdf").exists(), "a purged skill stays gone")


@story
def git_skill_sources(s):
    url = s.git_repo("tools", {"skills/lint/SKILL.md": "---\nname: lint\ndescription: v1\n---\nv1\n"})
    offline = {"SYNCA_NO_REGISTRY": "1"}
    found = s.run("skills", "discover", url, "--json", env=offline).out
    s.check("lint" in found, "discover")
    s.run("skills", "discover", url, env=offline)
    s.check("lint" in s.run("skills", "use", url, env=offline).out, "use prints a prompt")
    s.run("skills", "use", url, "--skill", "lint", "--json", env=offline)
    s.run("skills", "use", str(s.root / "repos/tools.git"), "--skill", "lint")
    s.check(not s.path(".agents/skills/lint").exists(), "use installs nothing")
    s.run("skills", "install", url, env=offline)
    s.check("v1" in s.read(".claude/skills/lint/SKILL.md"), "installed from git")
    s.git_repo("tools", {"skills/lint/SKILL.md": "---\nname: lint\ndescription: v2\n---\nv2\n"})
    s.run("skills", "update", env=offline)
    s.check("v2" in s.read(".claude/skills/lint/SKILL.md"), "updated from git")
    s.run("skills", "install", "file:///no/such.git", env=offline, code=5)
    s.run("skills", "discover", "uat/unreachable", env=offline, code=3)


@story
def skills_init(s):
    s.run("skills", "init", "fresh", "--json")
    s.run("skills", "init", "other", "--dir", str(s.work))
    s.check((s.work / "other/SKILL.md").exists(), "init in --dir")
    s.run("skills", "init", "other", "--dir", str(s.work), code=5)
    s.run("skills", "init", "../escape")
    s.check((s.work / "escape/SKILL.md").exists() and not (s.root / "escape").exists(), "name is reduced to a folder name")


@story
def mcp_registry(s):
    s.check("io.uat/files" in s.run("mcp", "search", "files", "--limit", "5", "--json").out, "search")
    page = s.run("mcp", "browse", "--limit", "1", "--json").json()
    s.run("mcp", "browse", "--limit", "1", "--cursor", "1")
    s.check(page, "browse page")
    s.run("mcp", "search", "web", "--cursor", "0")
    s.run("mcp", "info", "io.uat/web", "--version", "1.0.0", "--json")
    s.run("mcp", "info", "io.uat/files")
    s.run("mcp", "info", "io.uat/absent", code=3)
    s.run("mcp", "install", "io.uat/files", code=2)
    before = s.snapshot()
    s.run("mcp", "install", "io.uat/files", "--env", "UAT_TOKEN=" + CANARY, "--arg", "root=/tmp", "--dry-run", "--json")
    s.check(s.snapshot() == before, "install dry-run wrote")
    s.run("mcp", "install", "io.uat/files", "--env", "UAT_TOKEN=" + CANARY, "--arg", "root=/tmp",
          "--name", "files", "--package", "npm", "--transport", "stdio", "--enabled", "--version", "1.0.0",
          "--agents", "claude,grok", "--scope", "user")
    s.check("@uat/files" in s.read(".claude.json"), "installed")
    s.run("mcp", "install", "io.uat/files", "--name", "files", "--env", "UAT_TOKEN=x", "--arg", "root=/tmp", code=2)
    s.run("mcp", "install", "io.uat/files", "--name", "files", "--env", "UAT_TOKEN=" + CANARY, "--arg", "root=/tmp", "--force")
    out = s.run("mcp", "install", "io.uat/files", "--name", "files", "--env", "UAT_TOKEN=", "--arg", "root=/tmp",
                "--unset-env", "NONE", "--unset-header", "NONE", "--force").out
    s.check("env UAT_TOKEN: stored value kept" in out, "a blank keeps the value")
    s.check(CANARY in s.read(".claude.json"), "the stored value is still there")
    s.run("mcp", "install", "io.uat/web", "--header", "Authorization=Bearer " + CANARY, "--agents", "cursor")
    s.fake.mcp_version = "2.0.0"
    s.run("mcp", "update", "--dry-run", "--json", "--scope", "user")
    s.run("mcp", "update", "files", "--version", "2.0.0", "--agents", "claude")
    s.check("2.0.0" in s.read(".claude.json"), "updated to the new version")
    s.check(CANARY in s.read(".claude.json"), "update keeps the secret")
    s.check("/tmp" in s.read(".claude.json"), "update keeps the argument")
    s.fake.mcp_version = "3.0.0"
    s.run("mcp", "update", "files", "--arg", "root=/srv", "--cwd", str(s.work))
    s.check("/srv" in s.read(".claude.json"), "--arg replaces it")
    s.run("mcp", "update")
    s.run("mcp", "update", "unknown-server", code=2)


@story
def mcp_update_reports_failures(s):
    s.run("mcp", "install", "io.uat/files", "--name", "files", "--env", "UAT_TOKEN=" + CANARY, "--arg", "root=/tmp")
    s.run("mcp", "install", "io.uat/web", "--header", "Authorization=Bearer " + CANARY)
    s.fake.mcp_version = "2.0.0"
    s.fake.broken.add("io.uat/files")
    try:
        before = s.snapshot()
        result = s.run("mcp", "update", "--dry-run", code=5)
        s.check("failed: files" in result.out and "failed for files" in result.err, "names the server")
        s.check(s.snapshot() == before, "dry-run wrote")
        s.run("mcp", "update", "--json", code=5).json()
        s.check("mcp.example.test/2.0.0" in s.read(".claude.json"), "the other server is still updated")
    finally:
        s.fake.broken.clear()
    s.run("mcp", "update")
    s.check("@uat/files@2.0.0" in s.read(".claude.json"), "updates once the registry answers")


@story
def update_command_errors(s):
    # The release is darwin-arm64 only, and update says so before anything else.
    released = platform.system() == "Darwin" and platform.machine() == "arm64"
    result = s.run("update", "--check", code=1)
    want = "update only replaces" if released else "darwin-arm64 only"
    s.check(want in result.out + result.err, "refuses a binary it does not own")
    import shutil
    owned = s.path(".local/share/synca/bin/synca")
    owned.parent.mkdir(parents=True)
    shutil.copy2(s.binary, owned)
    s.path(".local/bin").mkdir(parents=True)
    s.path(".local/bin/synca").symlink_to(owned)
    for args in (["update", "--check"], ["update", "--check", "--json"], ["update", "--force"]):
        result = s.run(*args, code=1, binary=owned)
        said = (result.out + result.err).lower()
        if released:
            s.check("github" in said, "offline error names GitHub")
        else:
            s.check("darwin-arm64 only" in said, "no release for this platform: " + said)
    s.check(owned.read_bytes() == s.binary.read_bytes(), "a failed update leaves the binary alone")
    s.run("update", "--wat", code=2)
