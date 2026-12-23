# Formal checks

Three layers, from the design down to the code.

| Layer | Where | Run |
| --- | --- | --- |
| TLA+ models of the protocols | `specs/` | `bash formal/run-specs.sh` (Java) |
| Model-based properties on the real code, random file trees | `go/internal/core/model_test.go` (rapid) | `go test ./internal/core -run TestModel -rapid.checks=2000` in `go/` |
| Fuzz targets | `go/internal/*/fuzz_test.go` | `bash formal/run-fuzz.sh` (`FUZZTIME=30s`) |

Regression tests for each confirmed bug are in `go/internal/core/safety_test.go` and `go/internal/cli/safety_test.go`. `go test -race ./...` covers the concurrent ones.

## TLA+

Each `*.before.cfg` is the old design and must give a counterexample; the other configs must hold.

| Model | Property |
| --- | --- |
| `ConfigWrites` | Concurrent writers of one config lose no entry (lock, then read, then atomic rename) |
| `HookApproval` | Only a hook a person saw can be approved and written |
| `SkillReplace` | Replacing a skill folder never destroys the only copy, also when interrupted |

The models are written by hand. They check the design, and the tests check that the code follows it.

## Invariants checked on the code

| Invariant | Check |
| --- | --- |
| Syncing twice changes nothing the second time | model |
| A skip sync converges and deletes no content | model |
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
- Another program writing the same files between plan and apply. The lock only serializes synca.
- Directories are not fsynced after a rename, so a power cut is not covered.
- The Grok writer re-encodes TOML: comments and key order are lost (the old file is backed up).
- Hook approval gates writing, not execution: editing a script after sync changes what runs until the next sync reports it. Scripts outside the hook folder are not hashed.
- `provider clear` removes every MCP server from the agent config, including hand-added ones (it needs `--yes`; skills synca does not own are kept).
- Linux and Windows are not checked.
