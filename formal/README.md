# Formal checks

All layers with one command: `task formal` (model-based tests, TLA+ models, fuzzing; needs Java). CI runs them on every pull request and every push to `main`.

Three layers, from the design down to the code.

| Layer | Where | Run |
| --- | --- | --- |
| TLA+ models of the protocols | `specs/` | `bash formal/run-specs.sh` (Java) |
| Model-based properties on the real code, random file trees | `go/internal/core/*model_test.go`, `stale_plan_test.go` (rapid) | `go test ./internal/core -run TestModel -rapid.checks=1000` in `go/` |
| Fuzz targets | `go/internal/*/fuzz_test.go` | `bash formal/run-fuzz.sh` (`FUZZTIME=30s`) |

Regression tests for each confirmed bug are in `go/internal/core/safety_test.go` and `go/internal/cli/safety_test.go`. `go test -race ./...` covers the concurrent ones.

## TLA+

Each `*.before.cfg` is the old design and must give a counterexample; the other configs must hold.

| Model | Rule | Code | Checked on the code by |
| --- | --- | --- | --- |
| `ConfigWrites` | Concurrent writers of one config lose no entry (lock, then read, then atomic rename) | `safety.go` `lockWrites`, `hooks_state.go` `atomicWriteFile` | `safety_test.go` concurrent-writer tests under `go test -race` |
| `HookApproval` | Only a hook a person saw can be approved and written | `hooks_list.go` `TrustHook`, `hooks_sync.go` | hook approval tests in `safety_test.go` |
| `SkillReplace` | Replacing a skill folder never destroys the only copy, also when interrupted | `sync.go` `placeSkillLink`, `replaceDirWithCopy` | `TestModelKilledSyncLosesNothing` |
| `HookApply` | A hook sync killed between two steps still owns what it wrote, so a later remove or replace takes it out | `hooks_sync.go` `ApplyHooksPlan`, `hooks_state.go` `hookPending` | `TestCrashedHookSyncStillOwnsWhatItWrote` |
| `BackupRetention` | What a person wrote and a run overwrote is still in a backup, however often the run writes the file | `sync.go` `writeConfigFile`, `hooks_state.go` `pruneHookBackups` | `TestBackupsKeepTheFileFromBeforeALargeSync` |

The crash tests stop the real code at a numbered file system change (`step` in `safety.go`), then run it again. A new write or delete that should be covered needs a `step()` before it.

The models are written by hand. They check the design, and the tests check that the code follows it.

## Invariants checked on the code

| Invariant | Check |
| --- | --- |
| Syncing twice changes nothing the second time | model |
| A skip sync converges and deletes no content | model |
| Files edited between plan and apply (the CLI waits at a conflict prompt) lose no skill content and no server definition | `TestModelStalePlan*` |
| A sync or install killed before any change loses no skill content and no server definition, and two reruns finish it | `TestModelKilledSyncLosesNothing` |
| `keep-source` and `keep-target` end without that conflict, and what they replaced is backed up | model |
| A dry run writes nothing | model, `TestDryRunValuesNeverWrite`, `FuzzDryRunIsNeverSwallowed` |
| synca never deletes or overwrites a user's own content without an explicit destructive choice | model, safety tests |
| A link is repointed only when nothing is lost behind it | model, safety tests |
| A skill name stays inside the skill folders | `FuzzSkillKeyStaysInside` |
| Writes are atomic and replaced files are backed up | safety tests |
| A rewrite keeps what synca does not manage | `FuzzSettingsSplice`, `FuzzParseHooksFile`, safety tests |
| Approval covers exactly what was shown, and v0.6.3 approvals stay valid | safety tests, `TestHookHashKeepsV063Approvals` |
| An unknown `--agents` name changes nothing | `TestUnknownAgentNameStopsEveryCommand`, UAT |
| `provider clear` keeps skills synca does not own | `TestClearProvider*`, UAT |
| A failed `mcp update` exits non-zero | `TestMcpUpdateFailureExitsNonZero`, UAT |
| Secrets never reach output or logs | `FuzzSecretsNeverSurviveMasking`, UAT canary |

## Not covered

- The model-based tests use two skills, three agents and user scope. Project scope is covered by examples only.
- Another program writing a config while synca is rewriting that same file (between its read and its rename). The lock only serializes synca, so that program's change can be overwritten; it is in a backup only if it landed before the backup read.
- Edits between plan and apply are tested for skills and MCP in user scope, not for hooks or `remove` plans.
- The kill tests stop between file system calls, not inside one, and do not cover `remove`, `provider clear`, `mcp add` or the self-updater. After one killed run a redundant link can need a second rerun to be cleaned up.
- A backup list keeps the last 20 versions of a config across runs; older ones are gone.
- Directories are not fsynced after a rename, so a power cut is not covered.
- The Grok writer re-encodes TOML: comments and key order are lost (the old file is backed up).
- Hook approval gates writing, not execution: editing a script after sync changes what runs until the next sync reports it. Scripts outside the hook folder are not hashed.
- `provider clear` removes every MCP server from the agent config, including hand-added ones (it needs `--yes`; skills synca does not own are kept).
- Linux and Windows are not checked.
