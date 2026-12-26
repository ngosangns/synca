#!/usr/bin/env python3
"""Drive the synca-gpui window over its Dev socket and record every screen.

    python3 uat/gui.py [--out DIR] [--app PATH] [--bin PATH]

Needs macOS with a logged-in desktop. The window is built with
`--features devtools`, starts without taking the foreground, and runs against a
temporary HOME. Screenshots are drawn offscreen; no input reaches the desktop.
Every dev command the window publishes must be used. Exit 0 pass, 1 fail.
"""

import argparse
import json
import os
import shutil
import socket
import subprocess
import sys
import tempfile
import time
import traceback
from pathlib import Path

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
sys.path.insert(0, str(HERE))
sys.dont_write_bytecode = True

import harness  # noqa: E402

APP = ROOT / "apps/synca-gpui"


class Window:
    def __init__(self, app, box, env, out):
        self.out, self.used, self.shots, self.steps = out, set(), [], []
        self.path = Path(env["TMPDIR"]) / ("ns-dev-%d" % os.getuid()) / "synca.sock"
        self.log = open(out / "window.log", "w")
        self.process = subprocess.Popen([str(app)], env=env, cwd=box.work, stdout=self.log, stderr=self.log)
        deadline = time.time() + 40
        while True:
            try:
                self.send("ping")
                break
            except OSError:
                if time.time() > deadline or self.process.poll() is not None:
                    raise harness.Failure("the window never opened its socket; see window.log")
                time.sleep(0.2)

    def send(self, command, /, **fields):
        with socket.socket(socket.AF_UNIX) as sock:
            sock.settimeout(30)
            sock.connect(str(self.path))
            sock.sendall((json.dumps({"cmd": command, **fields}) + "\n").encode())
            data = b""
            while not data.endswith(b"\n"):
                chunk = sock.recv(65536)
                if not chunk:
                    break
                data += chunk
        self.used.add(command)
        reply = json.loads(data)
        self.steps.append({"cmd": command, **fields, "ok": reply.get("ok")})
        return reply

    def do(self, command, /, **fields):
        reply = self.send(command, **fields)
        if not reply.get("ok"):
            raise harness.Failure("%s %s: %s" % (command, fields, reply.get("error")))
        return reply.get("result")

    def wait(self, what, ready, seconds=40):
        deadline = time.time() + seconds
        while True:
            state = self.do("state")
            if ready(state):
                return state
            if time.time() > deadline:
                raise harness.Failure("timed out waiting for %s: %s" % (what, json.dumps(state)[:900]))
            time.sleep(0.1)

    def shot(self, name):
        path = self.out / ("%02d-%s.png" % (len(self.shots) + 1, name))
        result = self.do("screenshot", path=str(path), settle=True)
        if not path.is_file() or path.stat().st_size < 5000:
            raise harness.Failure("screenshot %s is empty" % name)
        self.shots.append({"file": path.name, "width": result["width"], "height": result["height"]})
        return path

    def close(self):
        self.process.terminate()
        try:
            self.process.wait(10)
        except subprocess.TimeoutExpired:
            self.process.kill()
        self.log.close()


def settled(state):
    return not state["busy"]


VIETNAMESE = "Tóm tắt tài liệu tiếng Việt: giữ đủ dấu ữ ợ ẫ đ Đ, câu dài để xem chữ có bị cắt không."
LONG = "mot-ten-ky-nang-that-dai-de-xem-cot-ten-co-bi-tran-ra-ngoai-khong"


def other_homes(app, box, env, out, window, fake, binary, invocations):
    """A first run with nothing installed, and a full one with Vietnamese and long names."""
    for kind in ("empty", "full"):
        other = harness.Sandbox("gui-" + kind, binary, fake, out, invocations)
        short = Path(tempfile.mkdtemp(prefix="sg-", dir="/tmp"))
        cli = other.path(".local/bin/synca")
        cli.parent.mkdir(parents=True)
        shutil.copy2(binary, cli)
        if kind == "full":
            body = "# Hướng dẫn\n\n" + "\n\n".join([VIETNAMESE] * 20)
            for name in ["tiếng-việt", LONG] + ["skill-%02d" % i for i in range(60)]:
                other.run("skills", "install", str(other.skill("src", name, body, VIETNAMESE)))
            for i in range(20):
                other.run("mcp", "add", "may-chu-%02d" % i, "--command", "/bin/echo", "--env", "GHI_CHU=xin chào")
        screen = Window(app, other, {**other.env, "TMPDIR": str(short), "NS_DEVTOOLS": "1", "NS_DEV_QUIET": "1"}, out)
        screen.shots, screen.steps = window.shots, window.steps
        try:
            expected = 82 if kind == "full" else 0
            screen.wait(kind + " list", lambda s: s["entries"] == expected and settled(s), 90)
            for light in (False, True):
                screen.do("theme", light=light)
                for width in (360, 768, 1280):
                    screen.do("resize", width=width, height=720)
                    time.sleep(0.4)
                    name = "%s-%d-%s" % (kind, width, "light" if light else "dark")
                    screen.shot(name)
                    if kind == "full":
                        screen.do("select", index=1)
                        time.sleep(0.4)
                        screen.shot(name + "-detail")
                        screen.do("select", index=0)
                        screen.do("panel", name="settings")
                        screen.wait("providers", lambda s: s["providers"]["status"] == "ready")
                        screen.shot(name + "-settings")
                        # Down to the provider filter.
                        screen.do("pointer", kind="wheel", x=width - 110, y=450, dy=-330)
                        time.sleep(0.3)
                        screen.shot(name + "-settings-filter")
                        screen.do("panel", name="closed")
                        screen.do("select", index=0, back=True)
                    else:
                        screen.do("install", source="local")
                        time.sleep(0.3)
                        screen.shot(name + "-install")
                        screen.do("close")
        finally:
            window.used |= screen.used
            screen.close()
            other.cleanup()
            shutil.rmtree(short, ignore_errors=True)


def seed(box):
    source = box.skill("src", "demo", "# Demo\n\nSelect this **markdown** text.")
    box.write("src/demo/notes.md", "# Notes\n")
    box.run("skills", "install", str(source))
    box.skill(".synca/local/skills", "drifted", "store version")
    box.skill(".claude/skills", "drifted", "claude version")
    box.run("skills", "install", "uat/skills@pdf")
    box.run("mcp", "add", "files", "--command", "/bin/echo", "--env", "TOKEN=" + harness.CANARY)
    box.run("mcp", "install", "io.uat/web", "--header", "Authorization=Bearer " + harness.CANARY)


def every_width(window):
    """List, detail, dialog and settings from the smallest window to a wide one."""
    for width in (384, 480, 719, 720, 800, 900, 1100, 1600):
        window.do("resize", width=width, height=640)
        time.sleep(0.2)
        window.shot("detail-%d" % width)
    for sidebar in (240, 290, 320):
        window.do("sidebar", width=sidebar)
        window.shot("list-%d" % sidebar)
    # The shortest window: the pinned footer commands must leave the list usable.
    for width in (384, 1100):
        window.do("resize", width=width, height=480)
        # One pane below 720: go back from the detail to the list and its footer.
        window.do("select", index=0, back=True)
        time.sleep(0.2)
        window.shot("short-%d" % width)
    window.do("select", index=0)
    for width in (384, 900):
        window.do("resize", width=width, height=640)
        window.do("install", source="local")
        window.shot("install-dialog-%d" % width)
        window.do("close")
        window.do("panel", name="settings")
        window.wait("providers", lambda s: s["providers"]["status"] == "ready")
        window.shot("settings-%d" % width)
        window.do("panel", name="closed")


def flows(window, box, fake):
    check = box.check
    listed = len(box.run("skills", "list", "--json").json()) + len(box.run("mcp", "list", "--json").json())
    state = window.wait("the list", lambda s: s["entries"] == listed and settled(s))
    check(state["scope"] == "user", "starts in user scope")
    check("install" in window.do("help")["commands"].__repr__(), "help lists commands")
    window.shot("list")

    for index in range(listed):
        window.do("select", index=index)
        state = window.wait("selection", lambda s: s["selected"] == index and settled(s))
        window.shot("entry-%s" % state["selection"]["key"])
    window.do("select", index=0)
    window.do("select", index=1, mode="add")
    check(len(window.do("state")["selection_rows"]) == 2, "add selects two")
    window.do("select", index=3, mode="range")
    check(len(window.do("state")["selection_rows"]) >= 3, "range selects a run")
    window.shot("bulk-selection")
    window.do("select", index=0)
    every_width(window)
    window.do("sidebar", width=300)
    window.do("resize", width=1280, height=820)
    window.do("select", index=0, back=True)
    window.do("menu", row=0)
    window.shot("row-menu")
    window.do("key", key="escape")
    check(not window.send("select", index=999)["ok"], "an out of range row is refused")
    window.do("select", index=0)
    window.do("drag", x=520, y=300, to_x=720, to_y=330)
    window.do("scroll", to="end")
    window.do("scroll", to="top")

    window.do("sidebar", width=480)
    check(window.do("state")["sidebarWidth"] == 480, "sidebar width")
    window.do("sidebar", width=4000)
    check(window.do("state")["sidebarWidth"] == 560, "sidebar width is clamped")
    window.do("sidebar", width=300)
    window.do("resize", width=1280, height=820)

    for source in ("local", "remote", "skills-sh"):
        window.do("install", source=source)
        window.shot("install-%s" % source)
    for name in ("mcp", "skill"):
        window.do("tab", name=name)
    window.do("close")
    check(not window.send("tab", name="mcp")["ok"], "tab needs an open dialog")
    for transport in ("stdio", "http", "sse", "json"):
        window.do("mcp", transport=transport, name="new", command="npx server", url="https://e.test/mcp",
                  env="A=1;B=2", headers="X-Key=v")
        window.shot("mcp-%s" % transport)
    window.do("close")

    for view in ("search", "trending", "hot", "all-time", "official"):
        window.do("registry", view=view, **({"query": "pdf"} if view == "search" else {}))
        state = window.wait("registry " + view, lambda s: s["registry"]["status"] in ("ready", "error"))
        if view == "official":
            check(state["registry"]["status"] == "error", "official without a token shows the error")
        else:
            check(state["registry"]["count"] >= 1, view + " lists a skill")
        window.shot("registry-%s" % view)
    window.do("registry", view="search", query="boom")
    window.wait("registry failure", lambda s: s["registry"]["status"] == "error")
    window.shot("registry-server-error")
    window.do("registry", view="search", query="pdf")
    window.wait("search", lambda s: s["registry"]["status"] == "ready")
    window.do("registry", select=0)
    window.wait("detail", lambda s: s["registry"]["selected"] and settled(s))
    time.sleep(0.5)
    window.shot("registry-detail")
    window.do("registry", repo="uat/skills")
    window.wait("repo", lambda s: s["registry"]["status"] in ("ready", "error"))
    window.shot("registry-repo")
    check(not window.send("registry", view="nope")["ok"], "unknown view is refused")

    for view in ("search", "browse"):
        window.do("mcpreg", view=view, **({"query": "files"} if view == "search" else {}))
        state = window.wait("mcp registry " + view, lambda s: s["mcpRegistry"]["status"] in ("ready", "error"))
        check(state["mcpRegistry"]["count"] >= 1, view + " lists a server")
        window.shot("mcp-registry-%s" % view)
    window.do("mcpreg", select=0)
    window.wait("server detail", lambda s: s["mcpRegistry"]["selected"])
    time.sleep(0.5)
    window.shot("mcp-registry-detail")
    window.do("close")

    before = box.snapshot()
    fake.rev, fake.mcp_version = 2, "2.0.0"
    for name, command, fields in (("updates", "updates", {"name": "check"}),
                                  ("restore", "updates", {"name": "restore"}),
                                  ("mcp-updates", "mcp-update", {"name": "all"})):
        window.do(command, **fields)
        state = window.wait(name + " plan", lambda s: s.get("plan") and settled(s))
        check(state["statusBar"] != "Working", name + " leaves the status bar on Working")
        window.shot("plan-%s" % name)
        window.do("key", key="escape")
    after = box.snapshot()
    changed = [k for k in set(before) | set(after)
               if before.get(k) != after.get(k) and "/Library/" not in k and "/.local/state/" not in k]
    check(not changed, "a dry-run plan in the window changed files: %s" % changed)

    window.do("panel", name="settings")
    state = window.wait("providers", lambda s: s["providers"]["status"] == "ready")
    check(state["providers"]["managed"] == 6, "six managed providers")
    window.shot("settings-providers")
    window.do("providers", query="claude")
    state = window.wait("filter", lambda s: s["providers"]["query"] == "claude")
    check(0 < state["providers"]["shown"] < state["providers"]["count"], "the filter narrows the list")
    window.do("providers", query="", sort="skills-desc")
    window.do("providers", reload=True)
    window.wait("reload", lambda s: s["providers"]["status"] == "ready")
    window.shot("settings-sorted")
    window.do("panel", name="activity")
    window.shot("activity")
    window.do("panel", name="closed")

    # A real click, a hovered tooltip and the wheel, sent to this window only.
    window.do("resize", width=900, height=640)
    time.sleep(0.3)
    window.wait("an idle window", settled)
    window.shot("failure-strip")
    # Close the probe failure; the rail only reaches this spot once it is gone.
    window.do("pointer", kind="click", x=868, y=26)
    time.sleep(0.3)
    rail = {"x": 880, "y": 60}
    window.do("pointer", **rail)
    time.sleep(1.2)
    window.shot("tooltip")
    window.do("pointer", kind="click", **rail)
    window.wait("the click", lambda s: s["screen"] == "settings")
    window.do("pointer", kind="wheel", x=600, y=400, dy=-600)
    time.sleep(0.3)
    window.shot("settings-wheeled")
    window.do("pointer", kind="click", **rail)
    window.wait("the second click", lambda s: s["screen"] != "settings")
    window.do("theme", light=True)
    window.shot("light-detail")
    window.do("theme", light=False)
    window.do("resize", width=1280, height=820)

    window.do("scope", name="workspace")
    window.wait("workspace", lambda s: s["scope"] == "workspace" and settled(s))
    window.shot("workspace-without-project")
    window.do("scope", name="user")
    window.wait("user", lambda s: s["scope"] == "user" and s["entries"] == listed and settled(s))
    window.do("fail")
    window.shot("cli-failure-toast")
    apply_flows(window, box, fake)
    window.do("perf", label="uat", frames=30)  # last: it redraws over the state for a while


def registry_flows(window, box, fake, preview, idle, activity):
    """Install from both registries, a switched-off provider, and what they show when empty or broken."""
    check = box.check

    def text(rel):
        return box.read(rel) if box.path(rel).exists() else ""

    box.run("skills", "remove", "pdf", "--purge", "--yes")
    box.run("mcp", "remove", "web", "--yes")
    window.do("registry", view="search", query="pdf")
    window.wait("search", lambda s: s["registry"]["status"] == "ready")
    window.do("registry", select=0)
    window.wait("the result", lambda s: s["registry"]["selected"] and settled(s))
    preview("preview")
    check(not box.path(".claude/skills/pdf").exists(), "a registry preview installed the skill")
    window.do("apply")
    idle("the registry install")
    check(box.path(".claude/skills/pdf/SKILL.md").exists(), "Install from the registry did not install")

    window.do("mcpreg", view="search", query="web")
    window.wait("mcp search", lambda s: s["mcpRegistry"]["status"] == "ready")
    window.do("mcpreg", select=0)
    window.wait("server detail", lambda s: s["mcpRegistry"]["selected"] and settled(s))
    time.sleep(0.5)
    preview("preview")
    check("mcp.example.test" not in text(".cursor/mcp.json"), "a preview added the server")
    window.do("apply")
    idle("the mcp registry install")
    check("mcp.example.test" in text(".cursor/mcp.json"), "Install from the MCP registry did not add it")

    # A provider that is switched off is left out of what the window writes.
    window.do("providers", toggle="cursor")
    window.do("panel", name="closed")
    window.do("mcp", transport="stdio", name="not-for-cursor", command="/bin/echo", url="", env="", headers="")
    preview("preview")
    window.do("apply")
    idle("the add with cursor off")
    check("not-for-cursor" in text(".claude.json"), "claude did not get the server")
    check("not-for-cursor" not in text(".cursor/mcp.json"), "a switched-off provider was written")
    window.do("providers", toggle="cursor")
    window.shot("provider-switched-on")
    window.do("panel", name="closed")

    window.do("mcpreg", view="search", query="nothing-has-this-name")
    window.wait("no results", lambda s: s["mcpRegistry"]["status"] == "ready" and s["mcpRegistry"]["count"] == 0)
    window.shot("mcp-registry-empty")
    fake.broken.add("io.uat/web")
    window.do("mcpreg", view="search", query="web")
    window.wait("mcp search", lambda s: s["mcpRegistry"]["count"] == 1 and s["mcpRegistry"]["status"] == "ready")
    window.do("mcpreg", select=0)
    time.sleep(1.5)
    window.shot("mcp-registry-detail-failed")
    fake.broken.clear()
    window.do("close")

    # Offline for synca's own releases: the check fails and says so.
    window.do("panel", name="settings")
    before = len(activity())
    window.do("updates", name="self")
    deadline = time.time() + 30
    while len(activity()) == before and time.time() < deadline:
        time.sleep(0.2)
    check("update --check" in activity()[-1]["command"], "Check for updates ran nothing")
    idle("the update check")
    window.shot("self-update-offline")
    window.do("panel", name="closed")


def apply_flows(window, box, fake):
    """What changes files: apply a plan, remove, sync all, and what goes wrong."""
    check = box.check

    def idle(what):
        time.sleep(0.5)
        return window.wait(what, settled)

    def activity():
        return "".join(f.read_text() for f in box.home.rglob("command-log.jsonl") if f.is_file())

    def activity_log():
        return [json.loads(line) for line in activity().splitlines()]

    def preview(command, **fields):
        window.do(command, **fields)
        return window.wait(command + " plan", lambda s: s.get("plan") and s["screen"].endswith("plan")
                           and settled(s))

    # Apply a plan: the files change, once, even on a double click.
    window.do("select", index=0, back=True)
    fake.rev, fake.mcp_version = 3, "3.0.0"
    preview("mcp-update", name="all")
    ran = activity().count("mcp update")
    window.do("apply")
    idle("the applied mcp update")
    check("mcp.example.test/3.0.0" in box.read(".claude.json"), "Apply did not update the MCP server")
    real = activity().count("mcp update") - ran
    check(real == 1, "a double click on Apply ran %d commands" % real)
    window.shot("applied")

    # A failed Apply stays on screen as a failure.
    fake.mcp_version = "4.0.0"
    preview("mcp-update", name="all")
    failed = window.do("state")["failures"]
    fake.broken.add("io.uat/web")
    window.do("apply")
    state = idle("the failed apply")
    fake.broken.clear()
    window.shot("apply-failed")
    check(state["failures"] > failed, "a failed Apply was reported as success")

    # Remove asks first; Escape changes nothing; confirming deletes everywhere.
    entries = window.do("state")["entries"]
    for index in range(entries):
        window.do("select", index=index)
        if window.do("state")["selection"]["key"] == "demo":
            break
    snapshot = box.snapshot()
    window.do("ask", name="remove")
    time.sleep(0.3)
    window.shot("ask-remove")
    window.do("key", key="escape")
    time.sleep(0.5)
    check(not window.send("confirm")["ok"], "Escape left the question open")
    check(box.path(".claude/skills/demo/SKILL.md").exists(), "a cancelled remove removed")
    window.do("ask", name="remove")
    window.do("confirm")
    state = window.wait("removal", lambda s: s["entries"] == entries - 1 and settled(s))
    check(not box.path(".claude/skills/demo").exists(), "the removed skill is still linked")

    # Sync all writes the hub copy to an agent that lost it, and leaves an edit alone.
    box.path(".claude/skills/pdf").unlink()
    edited = box.read(".claude/skills/drifted/SKILL.md")
    window.do("ask", name="sync-all")
    time.sleep(0.3)
    window.shot("ask-sync-all")
    window.do("confirm")
    idle("sync all")
    check(box.path(".claude/skills/pdf/SKILL.md").exists(), "Sync all did not restore the link")
    check(box.read(".claude/skills/drifted/SKILL.md") == edited, "Sync all overwrote an edited skill")
    window.shot("synced-all")

    # Wrong input stays on screen as a failure, not as a success notice.
    # Keyboard only: open the dialog and settings, and leave each again.
    for key, screen in (("cmd-3", "registry"), ("cmd-,", "settings")):
        if screen == "registry":  # cmd-1..4 switch tabs inside the open dialog
            window.do("install", source="local")
            time.sleep(0.5)
        window.do("key", key=key)
        window.wait(key, lambda s: screen in s["screen"])
        window.shot("keyboard-%s" % screen)
        window.do("key", key="escape" if screen == "registry" else "cmd-,")
        window.wait(key + " closed", lambda s: screen not in s["screen"])

    before = window.do("state")["failures"]
    window.do("mcp", transport="http", name="bad", url="ftp://nope")
    window.do("preview")
    time.sleep(0.3)
    state = window.do("state")
    check(state["failures"] > before, "a wrong URL was reported as success")
    check(state.get("plan") is None or not state["screen"].endswith("plan"), "a wrong URL made a plan")
    window.shot("mcp-wrong-url")
    window.do("close")

    # First install from a folder, preview then Apply, with a Vietnamese description.
    source = box.skill("Dự án của tôi", "ghi-chu", "Xin chào.", VIETNAMESE)
    window.do("install", source="local")
    preview("preview", source=str(source))
    check(not box.path(".claude/skills/ghi-chu").exists(), "a preview installed the skill")
    window.shot("install-preview")
    window.do("apply")
    window.wait("installed", lambda s: s["entries"] > 0 and settled(s)
                and box.path(".claude/skills/ghi-chu/SKILL.md").exists())
    window.do("close")
    idle("after install")

    before = window.do("state")["failures"]

    # The scope changes while the plan is being made: that plan must not be
    # offered, because Apply would write to the other scope.
    fake.delay = 2
    window.do("updates", name="check")
    window.do("scope", name="workspace")
    fake.delay, slow = 2, time.time()
    while time.time() - slow < 12 and window.do("state")["failures"] == before:
        time.sleep(0.2)
    fake.delay = 0
    window.shot("scope-changed-during-preview")
    state = window.do("state")
    check(not state["screen"].endswith("plan"), "a plan made for another scope is offered for Apply")
    check(state["failures"] > before, "a plan made for another scope was not refused")
    window.do("scope", name="user")
    window.wait("user again", lambda s: s["scope"] == "user" and s["entries"] > 0 and settled(s))
    registry_flows(window, box, fake, preview, idle, activity_log)
    short_window_with_failures(window, box)
    right_rows(window, box)
    secrets_stay_out_of_activity(window, box, activity)


def short_window_with_failures(window, box):
    """Several failures in the smallest window still leave rows to read."""
    box.check(window.do("state")["failures"] >= 2, "fewer than two failures are on screen")
    left = {}
    for width in (640, 800):
        window.do("resize", width=width, height=480)
        window.do("select", index=0, back=True)
        time.sleep(0.4)
        window.shot("failures-short-%d" % width)
        # A heading of 24 and a column head of 24 come before the first row of 32.
        left[width] = (window.do("state")["listHeight"] - 48) / 32
    window.do("resize", width=1280, height=820)
    box.check(left[640] >= 3 and left[800] >= 1.5, "rows left at 480 high: %s" % left)


def right_rows(window, box):
    """Remove acts on a key in the scope on screen, so the rows must be that scope's,
    and a selection must stay on the entries that were picked."""
    check = box.check

    # The user list is slow and the scope changes before it arrives.
    cli = box.path(".local/bin/synca")
    real = cli.with_name("synca-real")
    cli.rename(real)
    cli.write_text('#!/bin/sh\ncase "$*" in "skills list --scope user"*) '
                   '[ -e "$HOME/slow-user" ] && sleep 3 ;; esac\nexec "%s" "$@"\n' % real)
    cli.chmod(0o755)
    box.write("slow-user", "")
    window.do("scope", name="workspace")
    window.do("scope", name="user")
    window.do("scope", name="workspace")
    time.sleep(5)
    state = window.do("state")
    window.shot("late-user-list")
    check(state["scope"] == "workspace" and state["entries"] == 0,
          "%d user entries are listed as the workspace's" % state["entries"])
    box.path("slow-user").unlink()
    cli.unlink()
    real.rename(cli)
    window.do("scope", name="user")
    total = window.wait("user list", lambda s: s["scope"] == "user" and s["entries"] > 0 and settled(s))["entries"]

    # Two rows are picked, then another tool installs a skill that sorts first.
    window.do("select", index=1)
    window.do("select", index=2, mode="add")
    before = window.do("state")
    box.run("skills", "install", str(box.skill("src", "aaa-first", "# First")))
    window.do("install", source="local")
    window.do("preview", source=str(box.skill("src", "zzz-last", "# Last")))
    window.wait("a plan", lambda s: s.get("plan") and s["screen"].endswith("plan") and settled(s))
    window.do("apply")
    after = window.wait("both skills", lambda s: s["entries"] == total + 2 and settled(s))
    window.do("close")
    window.shot("selection-after-a-shift")
    check(after["selection"]["key"] == before["selection"]["key"],
          "the selection moved from %s to %s" % (before["selection"]["key"], after["selection"]["key"]))
    check(after["selection_rows"] == [row + 1 for row in before["selection_rows"]],
          "picked rows %s are now %s" % (before["selection_rows"], after["selection_rows"]))


def secrets_stay_out_of_activity(window, box, activity):
    window.do("mcp", transport="stdio", name="private", command="/bin/echo --key " + harness.CANARY,
              env="TEAM=" + harness.CANARY)
    window.do("preview")
    window.wait("a plan", lambda s: s.get("plan") and s["screen"].endswith("plan") and settled(s))
    window.do("apply")
    window.wait("the server", lambda s: settled(s) and "private" in box.read(".claude.json"))
    window.do("close")
    window.do("panel", name="activity")
    window.shot("activity-without-secrets")
    window.do("panel", name="closed")
    box.check("mcp add private" in activity(), "Activity does not show the command")
    box.check(harness.CANARY not in activity(), "Activity keeps a secret in plain text")


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--out")
    parser.add_argument("--app")
    parser.add_argument("--bin")
    args = parser.parse_args()
    out = Path(args.out or tempfile.mkdtemp(prefix="synca-gui-results-")).resolve()
    if out == ROOT or ROOT in out.parents:
        parser.error("results must stay outside the repository")
    out.mkdir(parents=True, exist_ok=True)

    app = Path(args.app) if args.app else APP / "target/release/synca-gpui"
    if not args.app:
        subprocess.run(["cargo", "build", "--release", "--locked", "--features", "devtools"], cwd=APP, check=True)
    work = Path(tempfile.mkdtemp(prefix="synca-gui-build-"))
    binary = Path(args.bin).resolve() if args.bin else work / "synca"
    if not args.bin:
        subprocess.run(["go", "build", "-o", str(binary), "./cmd/synca"], cwd=ROOT / "go", check=True)

    fake = harness.Fake()
    box = harness.Sandbox("gui-cli", binary, fake, out, [])
    # A unix socket path is limited to about 100 bytes, so TMPDIR must be short.
    short = Path(tempfile.mkdtemp(prefix="sg-", dir="/tmp"))
    installed = box.path(".local/bin/synca")
    installed.parent.mkdir(parents=True)
    shutil.copy2(binary, installed)
    env = {**box.env, "TMPDIR": str(short), "NS_DEVTOOLS": "1", "NS_DEV_QUIET": "1"}

    window, errors, published = None, [], set()
    try:
        seed(box)
        window = Window(app, box, env, out)
        published = {c["name"] if isinstance(c, dict) else c for c in window.do("help")["commands"]}
        flows(window, box, fake)
        check_secrets = json.dumps(window.do("state"))
        box.check(harness.CANARY not in check_secrets, "state holds a secret")
        other_homes(app, box, env, out, window, fake, binary, [])
    except Exception as failure:
        errors.append("%s: %s %s" % (type(failure).__name__, failure, traceback.format_exc()[-700:]))
        if window:
            try:
                window.shot("failure")
            except Exception:
                pass
    finally:
        if window:
            window.close()

    # A second launch with no CLI installed: the window must say so, not die.
    if not errors:
        installed.unlink()
        window2 = None
        try:
            window2 = Window(app, box, env, out)
            window2.shots = list(window.shots)
            time.sleep(2)
            state = window2.wait("a settled window", settled)
            box.check(state["entries"] == 0, "no entries without the CLI")
            box.check(state["failures"] == 1, "a missing CLI is not one clear failure")
            window2.shot("cli-missing")
            window.shots, window.used = window2.shots, window.used | window2.used
        except harness.Failure as failure:
            errors.append(str(failure))
        finally:
            if window2:
                window2.close()

    used = window.used if window else set()
    unused = sorted(published - used - {"help"})
    if not errors and unused:
        errors.append("dev commands never used: %s" % unused)
    summary = {"ok": not errors, "errors": errors, "checks": box.checks,
               "commands": len(published), "commandsRun": len(published & used),
               "screens": window.shots if window else [], "steps": window.steps if window else []}
    (out / "summary.json").write_text(json.dumps(summary, indent=2) + "\n")
    frames = "".join('<figure><img src="%s" width="900"><figcaption>%s</figcaption></figure>\n' % (s["file"], s["file"])
                     for s in summary["screens"])
    (out / "index.html").write_text("<!doctype html><title>synca window UAT</title>\n" + frames)
    box.save()
    box.cleanup()
    shutil.rmtree(short, ignore_errors=True)
    fake.close()
    print("window: %s, screens %d, checks %d, dev commands %d/%d" % (
        "PASS" if summary["ok"] else "FAIL", len(summary["screens"]), box.checks,
        summary["commandsRun"], summary["commands"]))
    for error in errors:
        print("    " + error[:1500])
    print("RESULT_DIR=%s" % out)
    return 0 if summary["ok"] else 1


if __name__ == "__main__":
    sys.exit(main())
