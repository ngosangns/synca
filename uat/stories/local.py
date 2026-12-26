"""Everything that works on the local machine: skills, mcp, sync, doctor, providers."""

import json
import sys

from harness import AGENT_MCP, AGENT_SKILLS, CANARY, story

LOCAL = ".synca/local/skills"


@story
def help_version_schema(s):
    for args in (["help"], ["--help"], ["-h"]):
        s.check("USAGE" in s.run(*args).out, "help text")
    for group in ("skills", "mcp", "sync", "hooks", "provider", "providers", "doctor", "skill", "update", "version", "schema"):
        for flag in ("--help", "-h"):
            s.check(s.run(group, flag).out.strip() != "", "%s %s prints help" % (group, flag))
    version = s.run("version").out.strip()
    s.check(version in s.run("--version").out, "--version agrees with version")
    s.check(s.run("-V").out.strip() != "", "-V prints")
    s.check(version.split()[-1] == s.run("version", "--json").json()["version"], "version --json agrees")
    catalog = s.run("schema", "--json").json()
    s.check(catalog["name"] == "synca", "schema name")
    s.check("USAGE" in s.run("schema", "--help").out, "schema help")
    s.check(s.run("schema", "mcp", "add", "--json").json() is not None, "one command's schema")
    s.check(s.run("schema").out.strip() != "", "schema text")


@story
def usage_errors(s):
    before = s.snapshot()
    for args in (
        ["nope"], ["skills"], ["skills", "nope"], ["skills", "install"], ["skills", "remove"],
        ["skills", "list", "--wat"], ["skills", "list", "--scope", "global"],
        ["mcp"], ["mcp", "nope"], ["mcp", "add"], ["mcp", "remove"],
        ["mcp", "add", "x", "--command", "c", "--env", "NOEQUALS"],
        ["mcp", "add", "x", "--command", "c", "--header", "A=b"],
        ["mcp", "add", "x", "--transport", "http", "--url", "https://e.test", "--header", "bad name=b"],
        ["sync"], ["sync", "nope"], ["sync", "skills", "--strict"], ["sync", "hooks", "--key", "k"],
        ["sync", "hooks", "--scope", "project"], ["sync", "hooks", "--no-hooks"],
        ["hooks"], ["hooks", "nope"], ["hooks", "list", "--scope", "project"],
        ["skill"], ["skill", "nope"], ["provider"], ["provider", "nope"],
    ):
        s.run(*args, code=2)
    doc = s.run("skills", "list", "--wat", "--json", code=2).json()
    s.check(doc["error"]["code"] == "usage", "json usage error")
    s.run("schema", "no", "such", code=2)
    s.check(s.snapshot() == before, "a rejected command wrote something")


@story
def skill_lifecycle(s):
    source = s.skill("src", "demo")
    before = s.snapshot()
    plan = s.run("skills", "install", str(source), "--dry-run", "--json").json()
    s.check(plan["actions"], "dry-run plans something")
    s.check(s.snapshot() == before, "dry-run wrote")
    s.run("skills", "install", str(source), "--dry-run=yes")
    s.check(s.snapshot() == before, "--dry-run=yes wrote")
    s.run("skills", "install", str(source))
    for agent, root in AGENT_SKILLS.items():
        s.check("name: demo" in s.read(root + "/demo/SKILL.md"), agent + " sees the skill")
    listed = s.run("skills", "list", "--json").json()
    s.check([x["key"] for x in listed] == ["demo"], "list shows demo")
    s.check("demo" in s.run("skills", "list").out, "text list")
    s.run("skills", "remove", "demo", "--agents", "cursor,kiro", "--dry-run", "--scope", "user")
    s.run("skills", "remove", "demo", "--agents", "cursor,kiro")
    s.check(not s.path(".cursor/skills/demo").exists(), "cursor unlinked")
    s.check(s.path(".claude/skills/demo").exists(), "claude untouched")
    s.run("skills", "remove", "demo", "--purge", code=6)
    s.check(s.path(LOCAL + "/demo").exists(), "purge without --yes keeps the skill")
    s.run("skills", "remove", "demo", "--purge", "--yes", "--json")
    s.check(not s.path(LOCAL + "/demo").exists(), "purged")


@story
def skill_install_keeps_user_folders(s):
    source = s.skill("src", "demo", "from the source")
    s.skill(".claude/skills", "demo", "my own notes")
    s.run("skills", "install", str(source), "--agents", "claude,cursor")
    s.check("my own notes" in s.read(".claude/skills/demo/SKILL.md"), "own folder kept on install")
    s.run("skills", "remove", "demo")
    s.check("my own notes" in s.read(".claude/skills/demo/SKILL.md"), "own folder kept on remove")


@story
def skill_bad_names(s):
    evil = s.write("src/evil/SKILL.md", "---\nname: ../../../victim\ndescription: x\n---\n").parent
    s.write("victim/keep", "mine")
    s.run("skills", "install", str(evil), code=2)
    s.check(s.read("victim/keep") == "mine", "nothing outside the skill dirs changed")
    s.run("skills", "install", str(s.path("does-not-exist")), code=3)
    s.run("skills", "remove", "not-installed", code=3)


@story
def skills_sync_conflicts(s):
    s.skill(LOCAL, "demo", "canonical")
    s.skill(".claude/skills", "demo", "claude edit")
    drift = s.run("doctor", "--json", code=8).json()
    s.check(drift["drift"], "doctor reports drift")
    s.check("claude" in s.run("doctor", code=8).out, "doctor text names claude")
    s.run("doctor", "--agents", "claude", "--scope", "user", code=8)
    s.check("clean" in s.run("doctor", "--agents", "cursor").out, "cursor alone is clean")
    plan = s.run("sync", "skills", "--no-registry", "--dry-run", "--json").json()
    s.check(plan["conflicts"], "conflict planned")
    s.run("sync", "skills", "--no-registry", "--json")
    s.check("claude edit" in s.read(".claude/skills/demo/SKILL.md"), "skip keeps both")
    for policy in ("keep-source", "keep-target"):
        s.run("sync", "skills", "--no-registry", "--on-conflict", policy, code=6)
    s.run("sync", "skills", "--no-registry", "--on-conflict", "bogus", code=2)
    s.run("sync", "skills", "--no-registry", "--on-conflict", "keep-source", "--yes",
          "--key", "demo", "--agents", "claude", "--scope", "user")
    s.check("canonical" in s.read(".claude/skills/demo/SKILL.md"), "keep-source applied")
    s.check(list(s.path(".local/state/synca/backups").rglob("SKILL.md")), "replaced folder was backed up")
    s.run("sync", "skills", "--no-registry", "--update")
    s.run("sync", "skills", "--no-registry")
    s.run("doctor", "--json")
    again = s.run("sync", "skills", "--no-registry", "--dry-run", "--json").json()
    s.check(not again["conflicts"], "converged")
    s.check(all(a["kind"].startswith("skip") or a["kind"] == "keep" for a in again["actions"]) or not again["actions"],
            "second plan has no changes: %s" % again["actions"][:3])


@story
def skills_keep_target(s):
    s.skill(LOCAL, "demo", "canonical")
    s.skill(".claude/skills", "demo", "claude edit")
    s.run("sync", "skills", "--no-registry", "--on-conflict", "keep-target", "--yes")
    s.check("claude edit" in s.read(LOCAL + "/demo/SKILL.md"), "keep-target promoted the agent copy")


@story
def mcp_lifecycle(s):
    before = s.snapshot()
    out = s.run("mcp", "add", "files", "--command", "/bin/echo", "--env", "TOKEN=" + CANARY,
                "--enabled", "--dry-run", "--json").out
    s.check(s.snapshot() == before, "dry-run wrote")
    s.run("mcp", "add", "files", "--transport", "stdio", "--command", "/bin/echo", "--env", "TOKEN=" + CANARY)
    s.run("mcp", "add", "web", "--transport", "http", "--url", "https://u:" + CANARY + "@e.test/mcp",
          "--header", "Authorization=Bearer " + CANARY, "--agents", "claude,grok", "--scope", "user")
    for agent in ("claude", "grok"):
        s.check("web" in s.read(AGENT_MCP[agent]), agent + " got web")
    s.check("web" not in s.read(AGENT_MCP["cursor"]), "cursor was not asked")
    s.check(s.path(AGENT_MCP["grok"]).stat().st_mode & 0o077 == 0, "new credential file is private")
    s.run("mcp", "list", "--json")
    s.run("mcp", "list")
    s.check(CANARY in s.run("mcp", "list", "--reveal", "--json", reveal=True).out, "--reveal shows it")
    s.run("mcp", "remove", "files", code=6)
    s.run("mcp", "remove", "files", "--keep-hub", code=2)
    s.run("mcp", "remove", "files", "--keep-hub", "--agents", "claude")
    s.check("files" not in s.read(AGENT_MCP["claude"]), "removed from claude")
    s.check("files" in s.read(".synca/local/mcp.json"), "hub kept")
    s.run("mcp", "remove", "files", "--yes", "--dry-run")
    s.run("mcp", "remove", "files", "--yes")
    s.check("files" not in s.read(".synca/local/mcp.json"), "removed from hub")


@story
def mcp_blank_keeps_the_stored_value(s):
    remote = ["--transport", "http", "--url", "https://e.test/mcp"]
    s.run("mcp", "add", "files", "--command", "/bin/echo", "--env", "TOKEN=" + CANARY, "--env", "OLD=1")
    s.run("mcp", "add", "web", *remote, "--header", "Authorization=Bearer " + CANARY, "--header", "X-Old=1")
    plan = s.run("mcp", "add", "files", "--command", "/bin/echo", "--env", "TOKEN=", "--dry-run").out
    s.check("env TOKEN: stored value kept" in plan, "the plan says it is kept")
    s.run("mcp", "add", "files", "--command", "/bin/echo", "--env", "TOKEN=", "--unset-env", "OLD")
    s.run("mcp", "add", "web", *remote, "--header", "Authorization=", "--unset-header", "X-Old")
    claude = s.read(AGENT_MCP["claude"])
    s.check(claude.count(CANARY) == 2, "both secrets are still there")
    s.check("OLD" not in claude and "X-Old" not in claude, "the unset ones are gone")


@story
def mcp_keeps_foreign_settings(s):
    s.write(".claude.json", '{"userID": 12345678901234567890, "mcpServers": {"mine": {"command": "a"}}}')
    s.write(".cursor/mcp.json", "{ broken")
    s.run("mcp", "add", "files", "--command", "/bin/echo", "--agents", "claude")
    doc = s.read(".claude.json")
    s.check("12345678901234567890" in doc, "big integer kept")
    s.check("mine" in doc, "own server kept")
    s.run("mcp", "add", "two", "--command", "/bin/echo", "--agents", "cursor", code=5)
    s.check(s.read(".cursor/mcp.json") == "{ broken", "an unreadable config is not overwritten")


@story
def mcp_sync_conflicts(s):
    s.run("mcp", "add", "files", "--command", "/bin/echo", "--agents", "claude,cursor")
    doc = s.load(".claude.json")
    doc["mcpServers"]["files"]["command"] = "/bin/cat"
    s.write(".claude.json", json.dumps(doc))
    plan = s.run("sync", "mcp", "--dry-run", "--json", "--scope", "user").json()
    s.check(plan["conflicts"], "conflict planned")
    s.run("doctor", code=8)
    s.run("sync", "mcp")
    s.check(s.load(".claude.json")["mcpServers"]["files"]["command"] == "/bin/cat", "skip keeps")
    s.run("sync", "mcp", "--on-conflict", "keep-target", code=6)
    s.run("sync", "mcp", "--on-conflict", "keep-source", "--yes", "--key", "files", "--agents", "claude")
    s.check(s.load(".claude.json")["mcpServers"]["files"]["command"] == "/bin/echo", "keep-source")
    again = s.run("sync", "mcp", "--dry-run", "--json").json()
    s.check(not again["conflicts"], "converged")


@story
def mcp_catalog_files(s):
    s.run("mcp", "add", "files", "--command", "/bin/echo", "--env", "TOKEN=" + CANARY)
    out = s.path("catalog.json")
    s.run("mcp", "export", "--out", str(out), "--scope", "user", "--json", reveal=True)
    s.check(CANARY in out.read_text(), "catalog keeps values")
    s.run("mcp", "export", "--out", str(s.path("c2.json")))
    s.run("mcp", "export", "--json", reveal=True)
    s.run("mcp", "remove", "files", "--yes")
    s.run("mcp", "import", str(out), code=6)
    s.run("mcp", "import", str(out), "--dry-run", "--json")
    s.run("mcp", "import", str(out), "--yes", "--agents", "claude", "--scope", "user")
    s.check("files" in s.read(".claude.json"), "imported")
    s.run("mcp", "import", s.fake.url + "/catalog.json", "--yes")
    s.check("from-url" in s.read(".claude.json"), "imported from a URL")
    s.run("mcp", "import", s.fake.url + "/missing.json", "--yes", code=5)
    s.write("bad.json", "nope")
    s.run("mcp", "import", str(s.path("bad.json")), "--yes", code=5)
    s.run("mcp", "import", code=2)


SERVER = '''import json, sys
for line in sys.stdin:
    msg = json.loads(line)
    if "id" not in msg:
        continue
    if msg["method"] == "initialize":
        result = {"protocolVersion": "2025-06-18", "capabilities": {"tools": {}}, "serverInfo": {"name": "uat", "version": "1"}}
    else:
        result = {"tools": [{"name": "echo", "description": "Echo", "inputSchema": {"type": "object"}}]}
    print(json.dumps({"jsonrpc": "2.0", "id": msg["id"], "result": result}), flush=True)
'''


@story
def mcp_probe(s):
    server = s.write("server.py", SERVER)
    s.run("mcp", "add", "good", "--command", sys.executable + " " + str(server), "--agents", "claude")
    s.run("mcp", "add", "dead", "--command", "/usr/bin/false", "--agents", "claude")
    doc = s.run("mcp", "probe", "--json", "--timeout", "10", "--scope", "user")
    s.check("echo" in doc.out or '"ok"' in doc.out, "probe result: " + doc.out[:400])
    s.run("mcp", "probe")
    s.run("mcp", "list", "--json")


@story
def providers_and_clear(s):
    source = s.skill("src", "demo")
    s.run("skills", "install", str(source))
    s.run("mcp", "add", "files", "--command", "/bin/echo")
    listed = s.run("providers", "list", "--json", "--scope", "user").json()
    s.check(listed, "providers listed")
    s.check(s.run("providers", "list").out.strip(), "text providers")
    s.run("provider", "clear", "claude", code=6)
    before = s.snapshot()
    s.run("provider", "clear", "claude", "--dry-run", "--json", "--scope", "user")
    s.check(s.snapshot() == before, "clear dry-run wrote")
    s.run("provider", "clear", "claude", "--yes")
    s.check(not s.path(".claude/skills/demo").exists(), "claude skill gone")
    s.check("files" not in s.read(".claude.json"), "claude mcp gone")
    s.check(s.path(".cursor/skills/demo").exists(), "cursor untouched")
    s.check(s.path(LOCAL + "/demo").exists(), "store untouched")
    s.run("provider", "clear", "nobody", "--yes", code=2)


@story
def clear_keeps_skills_of_your_own(s):
    source = s.skill("src", "demo")
    s.run("skills", "install", str(source))
    mine = s.skill(".claude/skills", "mine")
    outside = s.skill("dotfiles", "linked")
    s.path(".claude/skills/linked").symlink_to(outside)
    for flag in (["--dry-run"], ["--yes"]):
        out = s.run("provider", "clear", "claude", *flag).out
        s.check("kept: " + str(mine) in out, "own skill reported: " + out)
        s.check("kept: " + str(s.path(".claude/skills/linked")) in out, "own link reported: " + out)
    s.check((mine / "SKILL.md").exists(), "own skill survives")
    s.check(s.path(".claude/skills/linked").is_symlink(), "own link survives")
    s.check(not s.path(".claude/skills/demo").is_symlink(), "synca skill removed")


@story
def misspelled_agent_changes_nothing(s):
    s.run("skills", "install", str(s.skill("src", "demo")))
    s.run("mcp", "add", "files", "--command", "/bin/echo")
    before = s.snapshot()
    for command in (["mcp", "remove", "files", "--yes"], ["skills", "remove", "demo", "--purge", "--yes"],
                    ["sync", "all", "--yes", "--no-registry"], ["mcp", "add", "x", "--command", "/bin/echo"],
                    ["doctor"]):
        for names in ("calude", "claude,calude", ""):
            result = s.run(*command, "--agents", names, code=2)
            s.check("--agents" in result.err, "names the flag: " + result.err)
    s.check(s.snapshot() == before, "a rejected command wrote")
    s.run("mcp", "add", "hubonly", "--command", "/bin/echo", "--agents", "none")
    s.check("hubonly" not in s.read(".claude.json"), "none writes no agent")


@story
def bad_arguments_change_nothing(s):
    """Every command refuses a flag or argument it does not know."""
    s.run("skills", "install", str(s.skill("src", "demo")))
    s.run("mcp", "add", "files", "--command", "/bin/echo")
    before = s.snapshot()
    commands = sorted(s.run("schema", "--json").json()["commands"]) + ["hooks trust"]
    for command in commands:
        words = command.split()
        for bad in (["-agents", "claude"], ["--agnets=claude"], ["a1", "a2", "a3"]):
            if bad[0] == "a1" and command in ("skills search", "skills update", "mcp update", "mcp probe", "mcp search"):
                continue
            s.run(*words, *bad, code=2)
        s.check(s.snapshot() == before, "%s wrote after a bad argument" % command)
    add = ["mcp", "add", "x", "--command", "/bin/echo"]
    for bad in (["-agents=claude"], ["-dry-run"], ["--dry-run=ture"], ["--dry-run", "false"], ["--scope="],
                ["--cwd"], ["--agents", "claude", "--agents", "grok"], ["--", "--dry-run"], ["--log-file", "--dry-run"]):
        s.run(*add, *bad, code=2)
    for args in (["sync", "skills", "demo"], ["sync", "mcp", "--key="], ["sync", "hooks", "--update"],
                 ["provider", "clear", "claude", "cursor", "--yes"], ["help", "extra"]):
        s.run(*args, code=2)
    result = s.run("sync", "all", "-agents", "claude", "--yes", "--json", code=2)
    s.check(result.json()["error"]["code"] == "usage", "json usage error")
    s.check(s.snapshot() == before, "a rejected command wrote")


@story
def clear_keeps_mcp_servers_of_your_own(s):
    s.write(".claude.json", '{"theme":"dark","mcpServers":{"mine":{"command":"mine"}}}')
    s.run("mcp", "add", "added", "--command", "/bin/echo", "--agents", "claude")
    s.run("mcp", "add", "edited", "--command", "/bin/echo", "--agents", "claude")
    config = s.load(".claude.json")
    config["mcpServers"]["edited"]["args"] = ["by-hand"]
    s.write(".claude.json", json.dumps(config))
    before = s.snapshot()
    out = s.run("provider", "clear", "claude", "--dry-run").out
    s.check('would remove mcp server "added"' in out, "preview removes synca's: " + out)
    s.check('kept: mcp server "mine"' in out and "no record" in out, "preview keeps the user's: " + out)
    s.check('kept: mcp server "edited"' in out and "changed after" in out, "preview keeps the edit: " + out)
    s.check(s.snapshot() == before, "clear dry-run wrote")
    s.run("provider", "clear", "claude", "--yes", "--json")
    left = s.load(".claude.json")
    s.check(sorted(left["mcpServers"]) == ["edited", "mine"] and left["theme"] == "dark", "left: %s" % left)
    out = s.run("provider", "clear", "claude", "--all-mcp", "--dry-run").out
    s.check('would remove mcp server "mine"' in out, "full wipe preview: " + out)
    s.run("provider", "clear", "claude", "--all-mcp", "--yes")
    s.check("mcpServers" not in s.load(".claude.json"), "--all-mcp removes every server")


@story
def bundled_skill(s):
    s.run("skill", "check", code=3)
    s.run("skill", "install", "--json")
    s.run("skill", "check", "--json")
    dest = str(s.path("elsewhere"))
    s.run("skill", "install", "--dest", dest)
    s.run("skill", "check", "--dest", dest)
    s.write("elsewhere/SKILL.md", "edited")
    s.run("skill", "check", "--dest", dest, code=8)


@story
def project_scope(s):
    s.git(s.work, "init", "-q")
    source = s.skill("src", "demo")
    s.run("skills", "install", str(source), "--scope", "project")
    s.check((s.work / ".claude/skills/demo/SKILL.md").exists(), "project skill")
    s.check(not s.path(".claude/skills/demo").exists(), "user scope untouched")
    s.run("mcp", "add", "files", "--command", "/bin/echo", "--scope", "project", "--cwd", str(s.work))
    s.check("files" in (s.work / ".mcp.json").read_text(), "project mcp")
    for command in (["skills", "list"], ["mcp", "list"], ["providers", "list"]):
        s.run(*command, "--scope", "project", "--cwd", str(s.work), "--json")
    s.run("doctor", "--scope", "project", "--cwd", str(s.work), "--json")
    s.run("sync", "all", "--scope", "project", "--cwd", str(s.work), "--no-registry", "--no-hooks")
    s.run("mcp", "export", "--scope", "project", "--cwd", str(s.work), "--json", reveal=True)
    s.run("mcp", "probe", "--scope", "project", "--cwd", str(s.work), "--timeout", "3")
    there = ["--scope", "project", "--cwd", str(s.work)]
    s.run("skills", "install", str(source), *there)
    s.run("sync", "skills", *there, "--no-registry", "--json")
    s.run("sync", "mcp", *there)
    s.run("sync", "all", "--agents", "claude", "--on-conflict", "skip", "--yes", "--no-registry")
    s.run("skills", "update", *there)
    s.run("skills", "restore", *there)
    s.run("mcp", "install", "io.uat/files", *there, "--env", "UAT_TOKEN=x", "--arg", "root=/tmp", "--name", "reg")
    s.run("mcp", "import", s.fake.url + "/catalog.json", *there, "--yes")
    s.run("mcp", "update", *there, "--json")
    s.run("mcp", "remove", "files", *there, "--yes", "--json", "--dry-run")
    s.run("mcp", "remove", "files", *there, "--yes", "--json")
    s.run("skills", "remove", "demo", "--scope", "project", "--cwd", str(s.work), "--purge", "--yes")
    s.run("provider", "clear", "claude", "--scope", "project", "--cwd", str(s.work), "--yes")


@story
def logging_never_shows_secrets(s):
    log = str(s.path("synca.log"))
    result = s.run("mcp", "add", "files", "--command", "/bin/echo", "--env", "API_KEY=" + CANARY,
                   "--log-level", "trace", "--log-file", log)
    s.check("level=" in result.err.lower() or "DEBUG" in result.err, "trace logs on stderr")
    s.check(CANARY not in s.read("synca.log"), "log file holds a secret")
    s.run("sync", "mcp", "--debug")
    s.run("sync", "all", "--verbose", "--no-registry")
    s.run("mcp", "list", "--json", env={"SYNCA_LOG": "trace"})
    s.run("mcp", "list", env={"SYNCA_DEBUG": "1", "SYNCA_LOG_FILE": log})
    s.check(CANARY not in s.read("synca.log"), "log file holds a secret")
    s.run("version", "--log-level", "loud", code=2)


@story
def parallel_writers(s):
    import subprocess
    jobs = [subprocess.Popen([str(s.binary), "mcp", "add", "s%02d" % i, "--command", "/bin/echo"],
                             env=s.env, cwd=s.work, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)
            for i in range(12)]
    for job in jobs:
        _, err = job.communicate(timeout=90)
        s.check(job.returncode == 0, "parallel add failed: %s" % err)
    for rel in (".synca/local/mcp.json", ".claude.json"):
        servers = s.load(rel)["mcpServers"]
        s.check(len(servers) == 12, "%s kept %d of 12 servers" % (rel, len(servers)))
    s.record("12 parallel `synca mcp add` kept all 12 servers\n")
