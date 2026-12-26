"""Sandbox, recorder and fake registry for the synca UAT.

Every story runs the real binary with an environment built from scratch: a
temporary HOME and TMPDIR, stub `gh` and `defaults` commands, and a proxy that
points at a closed port, so nothing reaches the real home or the network.
"""

import json
import os
import pty
import re
import select
import shutil
import signal
import subprocess
import tempfile
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import parse_qs, unquote, urlparse

CANARY = "sk-uat-canary-7f3a9c1e"
STORIES = []


def story(fn):
    STORIES.append(fn)
    return fn


class Failure(Exception):
    pass


class Fake:
    """skills.sh, the GitHub tree API and the MCP registry on one local port."""

    def __init__(self):
        self.rev = 1
        self.mcp_version = "1.0.0"
        self.broken = set()  # registry names that answer 500
        self.requests = []
        self.delay = 0  # seconds before every answer, for a slow network
        fake = self

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *args):
                pass

            def do_GET(self):
                url = urlparse(self.path)
                query = {k: v[0] for k, v in parse_qs(url.query).items()}
                auth = self.headers.get("Authorization", "")
                fake.requests.append(url.path)
                time.sleep(fake.delay)
                status, body, headers = fake.route(unquote(url.path), query, auth)
                raw = body if isinstance(body, bytes) else json.dumps(body).encode()
                self.send_response(status)
                for key, value in headers.items():
                    self.send_header(key, value)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)

        self.server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.url = "http://127.0.0.1:%d" % self.server.server_address[1]
        threading.Thread(target=self.server.serve_forever, daemon=True).start()

    def close(self):
        self.server.shutdown()

    def skill_md(self):
        return "---\nname: pdf\ndescription: rev %d\n---\nUse it for PDF files.\n" % self.rev

    def server_record(self, name, version):
        record = {
            "server": {"name": name, "description": "UAT server " + name, "version": version},
            "_meta": {"io.modelcontextprotocol.registry/official": {
                "status": "active", "isLatest": True,
                "publishedAt": "2026-01-01T00:00:00Z", "statusChangedAt": "2026-01-01T00:00:00Z",
                "updatedAt": "2026-01-01T00:00:00Z"}},
        }
        if name == "io.uat/web":
            record["server"]["remotes"] = [{
                "type": "streamable-http", "url": "https://mcp.example.test/" + version,
                "headers": [{"name": "Authorization", "isRequired": True, "isSecret": True}]}]
        else:
            record["server"]["packages"] = [{
                "registryType": "npm", "identifier": "@uat/files", "version": version,
                "transport": {"type": "stdio"},
                "packageArguments": [{"type": "positional", "valueHint": "root", "isRequired": True}],
                "environmentVariables": [{"name": "UAT_TOKEN", "isRequired": True, "isSecret": True}]}]
        return record

    def route(self, path, query, auth):
        ok = lambda body: (200, body, {})
        missing = (404, {"error": "no such thing"}, {})
        denied = (401, {"error": "token required"}, {})
        listed = {"source": "uat/skills", "skillId": "pdf", "name": "pdf", "installs": 12}
        if path == "/api/search":
            q = query.get("q", "")
            if q == "ratelimit":
                return 429, {"error": "slow down"}, {"Retry-After": "7"}
            if q == "boom":
                return 500, {"error": "boom"}, {}
            if q == "junk":
                return 200, b"<html>not json", {}
            return ok({"query": q, "searchType": "fuzzy", "skills": [listed]})
        if path.startswith("/api/skills/"):
            return ok({"skills": [listed], "total": 1, "hasMore": False, "page": 0})
        if path == "/api/v1/skills/curated":
            if not auth:
                return denied
            return ok({"data": [{"owner": "uat", "totalInstalls": 12, "featuredRepo": "uat/skills",
                                 "featuredSkill": "pdf", "skills": []}],
                       "totalOwners": 1, "totalSkills": 1, "generatedAt": "2026-01-01T00:00:00Z"})
        if path.startswith("/api/v1/skills/audit/"):
            if path.endswith("/nobody"):
                return missing
            return ok({"id": "uat/skills/pdf", "source": "uat/skills", "slug": "pdf", "audits": [
                {"provider": "UAT", "slug": "uat", "status": "pass", "summary": "clean",
                 "auditedAt": "2026-01-01T00:00:00Z"}]})
        if path == "/api/v1/skills":
            if not auth:
                return denied
            return ok({"data": [], "pagination": {"page": 0, "perPage": 100, "total": 0, "hasMore": False}})
        if path.startswith("/api/v1/skills/"):
            return ok({"source": "uat/skills", "slug": "pdf", "installs": 12, "hash": "h",
                       "files": [{"path": "SKILL.md", "contents": self.skill_md()}]})
        if path.startswith("/api/download/uat/skills/pdf"):
            return ok({"hash": "h%d" % self.rev, "files": [{"path": "SKILL.md", "contents": self.skill_md()}]})
        if path == "/repos/uat/skills/git/trees/HEAD":
            return ok({"sha": "root%d" % self.rev, "truncated": False, "tree": [
                {"path": "pdf", "type": "tree", "sha": "tree%d" % self.rev},
                {"path": "pdf/SKILL.md", "type": "blob", "sha": "blob%d" % self.rev}]})
        if path == "/v0.1/servers":
            names = [n for n in ("io.uat/files", "io.uat/web") if query.get("search", "") in n]
            start = int(query.get("cursor") or 0)
            limit = int(query.get("limit") or 20)
            page = names[start:start + limit]
            meta = {"count": len(page), "nextCursor": str(start + limit) if start + limit < len(names) else ""}
            return ok({"servers": [self.server_record(n, self.mcp_version) for n in page], "metadata": meta})
        match = re.match(r"^/v0\.1/servers/(io\.uat/(?:files|web))/versions/(.+)$", path)
        if match:
            if match[1] in self.broken:
                return 500, {"error": "boom"}, {}
            version = self.mcp_version if match[2] == "latest" else match[2]
            return ok(self.server_record(match[1], version))
        if path == "/catalog.json":
            return ok({"version": 1, "servers": {"from-url": {"transport": "http", "url": "https://c.example.test/mcp"}}})
        return missing


class Result:
    def __init__(self, code, out, err):
        self.code, self.out, self.err = code, out, err

    def json(self):
        return json.loads(self.out)


class Sandbox:
    def __init__(self, name, binary, fake, out_dir, invocations):
        self.name, self.binary, self.fake = name, binary, fake
        self.invocations = invocations
        self.root = Path(tempfile.mkdtemp(prefix="synca-uat-")).resolve()
        self.home = self.root / "home"
        self.work = self.root / "work"
        self.tmp = self.root / "tmp"
        shims = self.root / "shims"
        for directory in (self.home, self.work, self.tmp, shims):
            directory.mkdir(parents=True)
        for tool in ("gh", "defaults"):
            (shims / tool).write_text("#!/bin/sh\nexit 1\n")
            (shims / tool).chmod(0o755)
        (self.home / ".gitconfig").write_text(
            "[user]\n\tname = uat\n\temail = uat@example.test\n[init]\n\tdefaultBranch = main\n")
        self.env = {
            "HOME": str(self.home), "TMPDIR": str(self.tmp), "LANG": "en_US.UTF-8", "TERM": "xterm",
            "PATH": "%s:/usr/bin:/bin" % shims, "GIT_CONFIG_NOSYSTEM": "1", "GIT_TERMINAL_PROMPT": "0",
            "HTTP_PROXY": "http://127.0.0.1:9", "HTTPS_PROXY": "http://127.0.0.1:9",
            "NO_PROXY": "127.0.0.1,localhost",
            "SKILLS_API_URL": fake.url, "SKILLS_DOWNLOAD_URL": fake.url,
            "GITHUB_API_URL": fake.url, "MCP_REGISTRY_URL": fake.url,
        }
        self.started = time.time()
        self.events = []
        self.cast_path = out_dir / (name + ".cast")
        self.log_path = out_dir / (name + ".log")
        self.checks = 0

    # recording

    def record(self, text):
        self.events.append([round(time.time() - self.started, 4), "o", text.replace("\r\n", "\n").replace("\n", "\r\n")])

    def save(self):
        header = {"version": 2, "width": 120, "height": 36, "timestamp": int(self.started), "title": self.name}
        lines = [json.dumps(header)] + [json.dumps(e) for e in self.events]
        self.cast_path.write_text("\n".join(lines) + "\n")
        self.log_path.write_text("".join(e[2] for e in self.events).replace("\r\n", "\n"))

    def cleanup(self):
        shutil.rmtree(self.root, ignore_errors=True)

    # assertions

    def check(self, condition, message):
        self.checks += 1
        if not condition:
            self.record("UAT FAIL: %s\n" % message)
            raise Failure(message)

    def _sweep(self, text, reveal):
        if not reveal:
            self.check(CANARY not in text, "a secret value reached the output")

    # running

    def _argv(self, args, binary):
        self.invocations.append(list(args))
        self.record("$ synca %s\n" % " ".join(args).replace(CANARY, "<secret>"))
        return [str(binary or self.binary)] + list(args)

    def run(self, *args, code=0, cwd=None, env=None, stdin=None, reveal=False, binary=None):
        argv = self._argv(args, binary)
        done = subprocess.run(argv, cwd=cwd or self.work, env={**self.env, **(env or {})},
                              input=stdin or "", capture_output=True, text=True, timeout=90)
        both = done.stdout + done.stderr
        self.record(both.replace(CANARY, "<secret>") + "[exit %d]\n" % done.returncode)
        self.check(done.returncode == code,
                   "synca %s: exit %d, want %d\n%s" % (" ".join(args), done.returncode, code, both[-1500:]))
        self.check("panic:" not in both, "synca %s panicked\n%s" % (" ".join(args), both[-3000:]))
        self._sweep(both, reveal)
        return Result(done.returncode, done.stdout, done.stderr)

    def tty(self, args, script, code=0, env=None):
        """Run on a real terminal. script is a list of (wait_for, reply); reply
        is text to type, or a callable to run while the prompt is waiting."""
        argv = self._argv(args, None)
        pid, fd = pty.fork()
        if pid == 0:
            os.chdir(self.work)
            os.execve(argv[0], argv, {**self.env, **(env or {})})
        output, offset, steps = "", 0, list(script)
        deadline = time.time() + 60
        try:
            while True:
                if time.time() > deadline:
                    os.kill(pid, signal.SIGKILL)
                    self.check(False, "terminal run of %s timed out:\n%s" % (args, output[-1500:]))
                if steps and steps[0][0] in output[offset:]:
                    offset = output.index(steps[0][0], offset) + len(steps[0][0])
                    reply = steps.pop(0)[1]
                    if callable(reply):
                        reply = reply()
                    os.write(fd, reply.encode())
                ready, _, _ = select.select([fd], [], [], 0.05)
                if not ready:
                    continue
                try:
                    chunk = os.read(fd, 4096)
                except OSError:
                    break
                if not chunk:
                    break
                text = chunk.decode(errors="replace")
                output += text
                self.record(text.replace(CANARY, "<secret>"))
        finally:
            os.close(fd)
        _, status = os.waitpid(pid, 0)
        got = os.waitstatus_to_exitcode(status)
        self.record("[exit %d]\n" % got)
        self.check(not steps, "prompt %r never appeared:\n%s" % (steps and steps[0][0], output[-1500:]))
        self.check(got == code, "terminal %s: exit %d, want %d\n%s" % (args, got, code, output[-1500:]))
        self._sweep(output, False)
        return output

    # files, relative to the sandbox HOME

    def path(self, rel):
        return self.home / rel

    def write(self, rel, content, mode=None):
        path = self.path(rel)
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(content)
        if mode is not None:
            path.chmod(mode)
        return path

    def read(self, rel):
        return self.path(rel).read_text()

    def load(self, rel):
        return json.loads(self.read(rel))

    def skill(self, rel, name, body="body", description="uat"):
        self.write("%s/%s/SKILL.md" % (rel, name), "---\nname: %s\ndescription: %s\n---\n%s\n" % (name, description, body))
        return self.path("%s/%s" % (rel, name))

    def snapshot(self):
        """Every file and link under HOME and work, for no-write assertions."""
        seen = {}
        for base in (self.home, self.work):
            for directory, dirs, files in os.walk(base):
                for entry in files + dirs:
                    path = Path(directory) / entry
                    rel = str(path.relative_to(self.root))
                    if path.is_symlink():
                        seen[rel] = "-> " + os.readlink(path)
                    elif path.is_file():
                        seen[rel] = path.read_bytes()
        return seen

    def git_repo(self, name, files):
        repo = self.root / "repos" / (name + ".git")
        repo.mkdir(parents=True, exist_ok=True)
        if not (repo / ".git").exists():
            self.git(repo, "init", "-q")
        for rel, content in files.items():
            (repo / rel).parent.mkdir(parents=True, exist_ok=True)
            (repo / rel).write_text(content)
        self.git(repo, "add", "-A")
        self.git(repo, "commit", "-qm", "uat")
        return "file://" + str(repo)

    def git(self, cwd, *args):
        subprocess.run(["git", "-C", str(cwd)] + list(args), env=self.env, check=True, capture_output=True)


AGENT_SKILLS = {
    "grok": ".grok/skills", "devin": ".config/devin/skills", "kiro": ".kiro/skills",
    "opencode": ".config/opencode/skills", "claude": ".claude/skills", "cursor": ".cursor/skills",
}
AGENT_MCP = {
    "grok": ".grok/config.toml", "devin": ".config/devin/mcp_config.json", "kiro": ".kiro/settings/mcp.json",
    "opencode": ".config/opencode/opencode.json", "claude": ".claude.json", "cursor": ".cursor/mcp.json",
}
