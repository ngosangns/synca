#!/usr/bin/env node
// In-repo check bots. Each role is a fixed list of commands; every run leaves
// meta.json, summary.json, summary.md and run.log in a folder outside the repo.
// Every step runs with a temporary HOME, so no check can touch yours.
//
//   node bots/run-bot.mjs --role <role> [--dry-run] [--out <dir>]
//   node bots/run-bot.mjs --report            # one table over all past runs
//
// Results default to $UAT_RESULTS_DIR, else ~/synca-uat/results.
// Exit: 0 every step passed, 1 a step failed, 2 bad usage.
import { execFileSync, spawn } from "node:child_process";
import { createWriteStream, existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { homedir, tmpdir } from "node:os";
import { dirname, join, relative, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const results = resolve(process.env.UAT_RESULTS_DIR ?? join(homedir(), "synca-uat", "results"));

const STEPS = {
  vet: { dir: "go", cmd: ["sh", "-c", 'test -z "$(gofmt -l .)" && go vet ./...'], about: "gofmt and go vet" },
  unit: { dir: "go", cmd: ["go", "test", "-count=1", "./..."], about: "Go unit and contract tests" },
  race: { dir: "go", cmd: ["go", "test", "-count=1", "-race", "./..."], about: "the same under the race detector" },
  model: {
    dir: "go",
    cmd: ["go", "test", "-count=1", "-timeout", "60m", "./internal/core", "-run", "TestModel|TestProp", "-rapid.checks={checks}", "-rapid.nofailfile"],
    about: "model-based and property tests on random input",
  },
  fuzz: { dir: ".", cmd: ["env", "FUZZTIME={fuzztime}", "bash", "formal/run-fuzz.sh"], about: "every Go fuzz target" },
  specs: { dir: ".", cmd: ["bash", "formal/run-specs.sh"], about: "TLA+ models (needs Java)" },
  uat: { dir: ".", cmd: ["python3", "-B", "uat/run.py", "--out", "{out}/uat"], about: "recorded CLI UAT" },
  upgrade: {
    dir: ".",
    cmd: ["python3", "-B", "uat/run.py", "--only", "upgrade", "--out", "{out}/upgrade"],
    about: "state written by the last release, read by this build",
  },
  "window-test": {
    dir: "apps/synca-gpui",
    cmd: ["cargo", "test", "--locked", "--features", "devtools"],
    about: "window unit tests",
  },
  "window-uat": {
    dir: ".",
    cmd: ["python3", "-B", "uat/gui.py", "--out", "{out}/window"],
    about: "recorded window UAT (needs a macOS desktop)",
  },
};

const ROLES = {
  unit: ["vet", "unit", "race"],
  formal: ["model", "specs", "fuzz", "window-test"],
  uat: ["uat"],
  upgrade: ["upgrade"],
  window: ["window-test", "window-uat"],
  gate: ["vet", "unit", "race", "model", "specs", "fuzz", "uat", "window-test", "window-uat"],
};

const usage = (message) => {
  console.error(`${message}\nusage: node bots/run-bot.mjs --role ${Object.keys(ROLES).join("|")} [--dry-run] [--out dir] | --report`);
  process.exit(2);
};

const args = process.argv.slice(2);
let role;
let out;
let dryRun = false;
let report = false;
for (let i = 0; i < args.length; i++) {
  if (args[i] === "--role") role = args[++i];
  else if (args[i] === "--out") out = args[++i];
  else if (args[i] === "--dry-run") dryRun = true;
  else if (args[i] === "--report") report = true;
  else usage(`unknown argument: ${args[i]}`);
}

if (report) {
  const rows = (existsSync(results) ? readdirSync(results).sort() : [])
    .map((name) => join(results, name, "summary.json"))
    .filter(existsSync)
    .map((file) => JSON.parse(readFileSync(file, "utf8")))
    .filter((run) => run.role);
  console.log("| run | role | commit | result | failed steps |\n| --- | --- | --- | --- | --- |");
  for (const run of rows) {
    const failed = run.steps.filter((s) => s.status !== "PASS").map((s) => s.name);
    console.log(`| ${run.started} | ${run.role} | ${run.commit} | ${run.ok ? "PASS" : "FAIL"} | ${failed.join(", ")} |`);
  }
  process.exit(0);
}

if (!Object.hasOwn(ROLES, role ?? "")) usage(role ? `unknown role: ${role}` : "missing --role");

const started = new Date().toISOString();
const stamp = started.replace(/[-:]/g, "").replace("T", "-").slice(0, 15);
const outDir = resolve(out ?? join(results, `${stamp}-${role}`));
if (!relative(root, outDir).startsWith("..")) usage(`results must stay outside the repository: ${outDir}`);

// The formal run is quick unless FORMAL_DEEP=1; the release gate is always deep.
const deep = process.env.FORMAL_DEEP === "1" || role === "gate";
const fill = (a) => a.replace("{out}", outDir).replace("{checks}", deep ? "1000" : "100").replace("{fuzztime}", deep ? "30s" : "5s");
const plan = ROLES[role].map((name) => ({ name, ...STEPS[name], cmd: STEPS[name].cmd.map(fill) }));
if (dryRun) {
  for (const step of plan) console.log(`${step.name.padEnd(12)} (${step.dir}) ${step.cmd.join(" ")}  # ${step.about}`);
  console.log(`results would go to ${outDir}`);
  process.exit(0);
}

const read = (command, ...a) => {
  try {
    return execFileSync(command, a, { cwd: root, encoding: "utf8", stdio: ["ignore", "pipe", "ignore"] }).trim();
  } catch {
    return "";
  }
};
// The toolchains keep their caches; everything else sees an empty HOME.
const home = mkdtempSync(join(tmpdir(), "synca-bot-home-"));
const env = { ...process.env, HOME: home };
for (const key of ["GOPATH", "GOCACHE", "GOMODCACHE"]) env[key] = read("go", "env", key) || env[key];
env.CARGO_HOME ??= join(homedir(), ".cargo");
env.RUSTUP_HOME ??= join(homedir(), ".rustup");
for (const key of Object.keys(env)) if (key.startsWith("XDG_")) delete env[key];

const meta = {
  role,
  started,
  commit: read("git", "rev-parse", "--short", "HEAD") || "unknown",
  dirty: read("git", "status", "--porcelain") !== "",
  node: process.version,
};
mkdirSync(outDir, { recursive: true });
writeFileSync(join(outDir, "meta.json"), JSON.stringify(meta, null, 2) + "\n");
const log = createWriteStream(join(outDir, "run.log"));

function runStep(step) {
  log.write(`\n=== ${step.name}: ${step.cmd.join(" ")}\n`);
  const t0 = Date.now();
  return new Promise((done) => {
    const child = spawn(step.cmd[0], step.cmd.slice(1), { cwd: join(root, step.dir), env, stdio: ["ignore", "pipe", "pipe"] });
    child.stdout.pipe(log, { end: false });
    child.stderr.pipe(log, { end: false });
    const finish = (code) => done({ name: step.name, status: code === 0 ? "PASS" : "FAIL", code, seconds: Math.round((Date.now() - t0) / 1000) });
    child.on("error", (error) => {
      log.write(`${error.message}\n`);
      finish(127);
    });
    child.on("close", finish);
  });
}

const steps = [];
for (const step of plan) {
  const result = await runStep(step);
  steps.push(result);
  console.log(`${result.status} ${result.name} (${result.seconds}s)`);
}
log.end();
rmSync(home, { recursive: true, force: true });

const summary = { ...meta, ok: steps.every((s) => s.status === "PASS"), steps };
writeFileSync(join(outDir, "summary.json"), JSON.stringify(summary, null, 2) + "\n");
writeFileSync(
  join(outDir, "summary.md"),
  [
    `# ${role} — ${summary.ok ? "PASS" : "FAIL"}`,
    "",
    `commit ${meta.commit}${meta.dirty ? " (uncommitted changes)" : ""}, ${meta.started}`,
    "",
    "| step | result | seconds |",
    "| --- | --- | --- |",
    ...steps.map((s) => `| ${s.name} | ${s.status} | ${s.seconds} |`),
    "",
  ].join("\n"),
);
console.log(`RESULT_DIR=${outDir}`);
process.exit(summary.ok ? 0 : 1);
