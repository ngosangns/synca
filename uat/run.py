#!/usr/bin/env python3
"""Run the synca CLI UAT against a freshly built binary.

    python3 uat/run.py [--bin PATH] [--out DIR] [--only NAME] [--previous REF]

Results (one asciicast and transcript per story, plus summary.json) go to a
folder outside the repository. Exit: 0 pass, 1 a story or coverage failed.
"""

import argparse
import json
import os
import shutil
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
import stories.local, stories.registry, stories.tty, stories.upgrade  # noqa: E402,E401,F401

# Commands the catalog leaves out on purpose.
UNLISTED = {"hooks trust"}


def build(src, dest):
    subprocess.run(["go", "build", "-o", str(dest), "./cmd/synca"], cwd=src, check=True)
    return dest


def build_previous(ref, work):
    """The released binary, built from the tagged sources (no worktree)."""
    tar = work / "previous.tar"
    made = subprocess.run(["git", "archive", "-o", str(tar), ref, "go", "skills"], cwd=ROOT, capture_output=True)
    if made.returncode != 0:
        print("uat: cannot read %s; fetch tags (git fetch --tags)" % ref)
        return None
    src = work / "previous"
    src.mkdir()
    subprocess.run(["tar", "-xf", str(tar), "-C", str(src)], check=True)
    return build(src / "go", work / "synca-previous")


def coverage(catalog, invocations):
    commands = set(catalog) | UNLISTED
    seen = {name: set() for name in commands}
    for args in invocations:
        words = [a for a in args]
        for size in (2, 1):
            name = " ".join(words[:size])
            if name in commands:
                seen[name].update(a.split("=")[0] for a in words[size:] if a.startswith("--"))
                seen[name].add("")
                break
    missing_commands = sorted(n for n in commands if not seen[n])
    wanted = [(n, f) for n, c in catalog.items() for f in c["flags"]]
    missing_flags = sorted("%s %s" % (n, f) for n, f in wanted if f not in seen[n])
    return {
        "commands": len(commands), "commandsRun": len(commands) - len(missing_commands),
        "flags": len(wanted), "flagsRun": len(wanted) - len(missing_flags),
        "missingCommands": missing_commands, "missingFlags": missing_flags,
    }


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--bin")
    parser.add_argument("--out")
    parser.add_argument("--only")
    parser.add_argument("--previous", help="release tag to upgrade from (default: the newest one)")
    args = parser.parse_args()

    out = Path(args.out or tempfile.mkdtemp(prefix="synca-uat-results-")).resolve()
    if out == ROOT or ROOT in out.parents:
        parser.error("results must stay outside the repository")
    out.mkdir(parents=True, exist_ok=True)
    work = Path(tempfile.mkdtemp(prefix="synca-uat-build-"))
    binary = Path(args.bin).resolve() if args.bin else build(ROOT / "go", work / "synca")
    if not args.previous:
        args.previous = subprocess.run(["git", "describe", "--tags", "--abbrev=0", "--match", "v*"],
                                       cwd=ROOT, capture_output=True, text=True).stdout.strip() or "HEAD"
    previous = build_previous(args.previous, work)
    changed = subprocess.run(["git", "diff", "--quiet", args.previous, "--", "skills/synca"], cwd=ROOT).returncode == 1

    fake = harness.Fake()
    invocations, results = [], []
    for story in harness.STORIES:
        name = story.__name__
        if args.only and args.only not in name:
            continue
        fake.rev, fake.mcp_version = 1, "1.0.0"
        box = harness.Sandbox(name, binary, fake, out, invocations)
        box.old_binary, box.bundled_skill_changed = previous, changed
        started, error = time.time(), ""
        try:
            story(box)
        except harness.Failure as failure:
            error = str(failure)
        except Exception:
            error = traceback.format_exc()
        finally:
            box.save()
            box.cleanup()
        results.append({"story": name, "ok": not error, "checks": box.checks,
                        "seconds": round(time.time() - started, 1), "error": error})
        print("%s %s (%d checks)" % ("PASS" if not error else "FAIL", name, box.checks))
        if error:
            print("    " + error.replace("\n", "\n    ")[:2500])

    catalog = json.loads(subprocess.run(
        [str(binary), "schema", "--json"], capture_output=True, text=True, check=True,
        env={"HOME": str(work), "PATH": "/usr/bin:/bin"}).stdout)["commands"]
    cover = coverage(catalog, invocations)
    failed = [r for r in results if not r["ok"]]
    gap = not args.only and (cover["missingCommands"] or cover["missingFlags"])
    summary = {"ok": not failed and not gap, "stories": len(results), "failed": len(failed),
               "checks": sum(r["checks"] for r in results), "invocations": len(invocations),
               "coverage": cover, "results": results}
    (out / "summary.json").write_text(json.dumps(summary, indent=2) + "\n")
    print("stories %d, failed %d, checks %d, synca runs %d" % (
        summary["stories"], summary["failed"], summary["checks"], summary["invocations"]))
    print("commands %d/%d, flags %d/%d" % (
        cover["commandsRun"], cover["commands"], cover["flagsRun"], cover["flags"]))
    if gap:
        print("not covered: %s %s" % (cover["missingCommands"], cover["missingFlags"]))
    shutil.rmtree(work, ignore_errors=True)  # the built binaries
    print("RESULT_DIR=%s" % out)
    return 0 if summary["ok"] else 1


if __name__ == "__main__":
    sys.exit(main())
