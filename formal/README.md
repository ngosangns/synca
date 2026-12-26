# Formal checks

```sh
task formal                  # quick: model and property tests, TLA+, fuzzing, window tests (needs Java and Rust)
FORMAL_DEEP=1 task formal    # deep: 1000 cases for each property, 30 s for each fuzz target
```

CI runs the Go tests, the race detector, the models (300 cases), the TLA+ configs and the fuzz targets on every pull request and every push to `main`. CI cannot build the window, so its tests run only on a Mac: `task formal` or `task dev:test`.

| Layer | Where | Run alone |
| --- | --- | --- |
| TLA+ models of the protocols | `specs/` | `bash formal/run-specs.sh` |
| Models and properties on the real Go code (rapid) | `go/internal/**`, tests named `TestModel*` and `TestProp*` | `go test ./internal/core -run 'TestModel\|TestProp' -rapid.checks=1000` in `go/` |
| Properties on the real window code (proptest) | `apps/synca-gpui/src/engine.rs`, `mod properties` | `cargo test properties` in `apps/synca-gpui/` |
| Fuzz targets | `go/internal/*/fuzz_test.go` | `FUZZTIME=30s bash formal/run-fuzz.sh` |

All of this is testing. TLC checks the models completely within their small bounds; nothing here proves the code.

## Map

Every state machine, ordering rule, conservation rule, permission rule and pure calculation, with what checks it. Paths are under `go/internal/` unless they say otherwise. "Examples" means hand-picked cases, not generated ones.

### Order of events, crashes, several actors

| Rule | Code | Checked by |
| --- | --- | --- |
| Concurrent synca writers of one config lose no entry | `core/safety.go` `lockWrites`, `core/hooks_state.go` `atomicWriteFile` | TLA+ `ConfigWrites`; `TestConcurrentAddsAllSurvive` under `-race` |
| A file saved by another program is not replaced | `core/safety.go` change check before rename | `TestAConfigSavedByAnotherProgramIsNotReplaced`, `TestHooksSyncDoesNotReplaceASaveByAnotherProgram`, `TestClearProviderKeepsASaveByAnotherProgram` |
| Files changed between plan and apply lose no content | `core/sync.go` apply, `core/manage.go` remove | `TestModelStalePlan*` (skills, MCP), `TestRemoveChecksAgainBeforeItDeletes`, `TestMcpRemoveKeepsAServerChangedAfterThePlan`, `TestAStaleHooksPlanIsRefused` |
| Replacing a skill folder never destroys the only copy | `core/sync.go` `placeSkillLink`, `replaceDirWithCopy` | TLA+ `SkillReplace`; `TestModelKilledSyncLosesNothing`, `TestAKilledSyncOfTheExampleSettles`, `TestALeftoverLinkDoesNotKeepTheOtherVersion` |
| A killed sync or install loses nothing, and reruns finish it | `core/sync.go` | `TestModelKilledSyncLosesNothing`, `TestAKilledSyncOfTheExampleSettles`, `TestALeftoverLinkDoesNotKeepTheOtherVersion` (user and project scope) |
| Any sequence of install, edit, sync, remove, purge, with killed runs, keeps every user-written skill | `core/manage.go`, `core/sync.go` | `TestModelRandomSkillOperations` |
| A killed hook sync still owns what it wrote | `core/hooks_sync.go` `ApplyHooksPlan`, `core/hooks_state.go` `hookPending` | TLA+ `HookApply`; `TestCrashedHookSyncStillOwnsWhatItWrote` |
| Any sequence of hook add, edit, remove, hand edit and sync never doubles or drops an entry, also when hooks share a command | `core/hooks_sync.go` | `TestModelRandomHookOperations`, `TestModelHooksSharingACommand`, `hooks_rewritten_test.go` |
| What a person wrote stays in a backup however often a run writes the file | `core/sync.go` `writeConfigFile`, `core/hooks_state.go` `pruneHookBackups` | TLA+ `BackupRetention`; `TestBackupsKeepTheFileFromBeforeALargeSync` |
| A killed self-update leaves a command that runs | `updater/layout.go` `rotateIntoPlace` | `TestKilledUpdateLeavesACommandThatRuns` (every step) |
| The window app is swapped in one step and comes back after a killed update | `updater/window.go`, `updater/swap_darwin.go` | `updater/killed_test.go`, `stages_test.go`, `failure_test.go` (examples) |
| Only one self-update at a time; the command changing underneath stops it | `updater/updater.go` | `TestOnlyOneUpdateAtATime`, `TestUpdateStopsWhenTheCommandChangedUnderIt` |
| A window answer that arrives late is dropped | `apps/synca-gpui/src/mcp_registry.rs`, `providers.rs`, `registry.rs` | sequence tests (examples) |
| A window plan for another scope is not offered for Apply; a double click applies once | `apps/synca-gpui/src/main.rs` | recorded UAT `uat/gui.py` |

### Conservation and ownership

| Rule | Code | Checked by |
| --- | --- | --- |
| Syncing twice changes nothing; skip deletes nothing; keep-source and keep-target converge and back up | `core/sync.go` | `TestModelSkillSync*`, `TestModelConflictPolicy*`, `TestModelMcpSync` (both scopes) |
| `provider clear` removes only MCP servers synca wrote and nobody changed since | `core/mcp_written.go`, `core/manage.go` | `TestModelClearTakesOnlySyncasServers`, `TestAKilledWriteOverTheUsersEntryIsNotCleared`, `TestClearAfterTheKilledAddCIFound`, `mcp_written_test.go` |
| `provider clear` keeps skills synca does not own | `core/manage.go` | `risky_test.go` (examples), UAT |
| Remove without purge keeps the only copy; a failed purge keeps the origin | `core/manage.go` | `TestModelRandomSkillOperations`, `TestRemoveKeepsTheLastCopy`, `TestAFailedPurgeKeepsTheOrigin` |
| A credential does not follow a server that became another one (URL origin; package or program a command runs), and the plan names what is dropped | `core/mcp_identity.go`, writers in `core/sync.go`, `core/mcp_update.go` | `TestSameMcpServer`, `TestPropSameMcpServerURL`, `TestCredentialsDoNotFollowAnotherServer`, `TestMcpUpdateDoesNotTakeCredentialsToANewHost`, `TestHeadersStayWithTheirServer` |
| Over the same server a blank env or header value keeps the stored one; only `--unset-env`/`--unset-header` removes it | `core/mcp_stored.go` | `TestABlankKeepsTheStoredValue`, `TestABlankOnANewServerStaysBlank`, `TestAKeptValueIsEachConfigsOwn`, `TestABlankDoesNotCarryAValueToAnotherServer`, `TestUnsetRemovesAStoredValueEverywhere`, `TestImportingABlankKeepsTheStoredValue` |
| A rewrite keeps unknown keys, large integers, file mode and links | `core/sync.go`, `core/hooks_adapter.go` | `FuzzSettingsSplice`, `FuzzParseHooksFile`, `safety_test.go`, `resilience_test.go`, `mode_test.go` |
| A config that does not parse is not rewritten | `core/sync.go`, `core/lock.go`, `core/hooks_adapter.go` | `resilience_test.go`, `TestLockUnparseableIsLeftAlone`, `TestParseErrorLeavesFileUntouched` |

### Permission and secrets

| Rule | Code | Checked by |
| --- | --- | --- |
| Only a hook a person saw is approved; approval covers its scripts; old approvals stay valid | `core/hooks_list.go` `TrustHook` | TLA+ `HookApproval`; `safety_test.go`, `hooks_compat_test.go`, `TestHooksTrustNeedsATerminalAndTypedApproval` |
| A blocking hook blocks in OpenCode | `core/opencode_hooks_plugin.js` | `TestOpenCodePluginRuntime` (examples, needs Node) |
| Destructive commands need `--yes`; an unknown flag or agent changes nothing; a dry run writes nothing | `cli/args.go`, `cli/cli.go` | `args_test.go`, `p3_test.go`, `FuzzDryRunIsNeverSwallowed`, `TestUnknownAgentNameStopsEveryCommand` |
| A downloaded or cloned skill cannot write or link outside its folder | `core/fetch.go`, `core/discover.go` | `clone_escape_test.go`, `escape_test.go`, `TestSnapshotRejectsUnsafePaths`, `FuzzSkillKeyStaysInside`, `TestPropSkillKeys` |
| Secrets never reach output or logs | `core/redact.go`, `logx/` | `FuzzSecretsNeverSurviveMasking`, `TestPropWithoutLogin`, `clone_log_test.go`, `secret_test.go`, `redact_test.go` |
| Window Activity holds no credential | `apps/synca-gpui/src/engine.rs` `shown_command` | proptest `activity_never_keeps_a_credential` |
| Private files are written private | `core/lock.go`, `core/mcp_catalog.go` | `private_lock_test.go`, `TestNewConfigWithSecretsIsPrivate` |

### Pure calculations, parsers, encoders

| Calculation | Code | Checked by |
| --- | --- | --- |
| Every agent's MCP format reads back what was written | `core/sync.go` writers, `core/scan.go` | `TestPropEveryAgentFormatRoundTrips` |
| Catalog export then import is the same | `core/mcp_catalog.go` | `TestPropCatalogRoundTrips` |
| Installed registry arguments rebuild the same command; URL variables round-trip | `core/mcp_registry.go`, `core/mcp_update_args.go` | `TestPropInstalledArgsRebuildTheSameCommand`, `TestPropURLVariablesRoundTrip` |
| `--command` splitting | `core/manage.go` `ParseCommandLine` | `TestPropCommandLineSplit` |
| The window's quoting is read back by the CLI | `apps/synca-gpui/src/main.rs` `shell_quote` | shared file `core/testdata/window_command_lines.json`, read by a Go and a Rust test (examples) |
| Project lock hashes equal the skills CLI's | `core/lock.go` `ComputeFolderHash` | `TestProjectLockHashMatchesTheSkillsCLI` (golden values from `skills@1.12.2`'s algorithm) |
| Hook hash is unambiguous; reordering an entry does not change its owner | `core/hooks_model.go`, `core/hooks_sync.go` | `TestHookHashIsUnambiguous`, hook random model |
| Fingerprint and transport names | `core/models.go`, `core/scan.go` | `scan_test.go`, format round trip |
| Source strings (`owner/repo@skill`, URL, path) | `core/source.go` | `TestParseSource` (examples) |
| Lock files keep unknown fields | `core/lock.go`, `core/mcp_lock.go` | `registry_flow_test.go`, `mcp_lock_test.go` (examples) |
| When update and restore reinstall | `core/update.go`, `core/fetch.go` | `registry_fetch_test.go`, `registry_flow_test.go` (examples) |
| Which release is installed: newer only, digest must match | `updater/release.go`, `updater/updater.go` | `TestUpdateDecisionTable` (every combination), `updater_test.go` |
| Registry and MCP registry answers, probe answers | `registry/`, `mcpregistry/`, `mcpclient/` | their `*_test.go` against a local server (examples) |
| Window reads any CLI output or damaged file without stopping | `apps/synca-gpui/src/engine.rs` | proptests `parsers_accept_any_text`, `probe_age_*` |
| Window import of pasted MCP JSON | `apps/synca-gpui/src/main.rs` `parse_json_mcp` | examples |
| Window selection follows its entry, table and tree layout, token estimates, sorting | `apps/synca-gpui/src/main.rs`, `bench.rs`, `providers.rs` | examples and reference comparisons |
| JSON output matches the published schemas | `cli/planjson.go`, `schema/` | `contract_test.go` |

### Nothing checks

| Code | Why |
| --- | --- |
| Window drawing (`view.rs`, `panes.rs`, `detail.rs`, `browser.rs`) | Looks need a screen; the recorded UAT covers the main flows |
| `cli/doctor_preferences.go` beyond its one test, text layout of CLI output | Display only |
| Linux and Windows window, `updater/swap_other.go` in use | Needs those systems |

## TLA+

Each `*.before.cfg` is the old design and must give a counterexample; the other configs must hold. The models are written by hand, so they check the design and the tests above check that the code follows it.

The crash tests stop the real code at a numbered file system change (`step` in `core/safety.go`, `step` in `updater/layout.go`), then run it again. A new write or delete that should be covered needs a `step()` before it.

## Limits

- The models use two or three skills, hooks or servers, a few agents and short sequences. A property runs 100 random cases in the quick set, 300 in CI, 1000 in the deep set.
- The kill tests stop between file system calls, not inside one, and not inside `provider clear` or `mcp add`.
- Another program writing a config between synca's last check and its rename can still be overwritten. The same holds for edits to synca's own `hooks.json` during a write.
- Directories are not fsynced after a rename, so a power cut is not covered.
- The installed-arguments property leaves out an argument equal to the package spec, and optional positional arguments set out of order: both are ambiguous in a stored command.
- Project lock hashes are compared with values computed once from the skills CLI's algorithm, not by running that CLI here.
- A backup list keeps the last 20 versions of a config across runs.
- The Grok writer re-encodes TOML, so comments and key order are lost (the old file is backed up).
- Hook approval gates writing, not execution. Scripts outside the hook folder are not hashed.
- Which package a command runs is read from the launchers synca knows (npx, uvx, pipx, uv, docker, script interpreters). A flag it does not know makes any change of that line count as another server. A program that takes its server address as an argument (`mcp-remote`) counts as the same program.
- Hooks sharing a command whose matcher was also edited by hand cannot be told apart; a lock written by 0.10.0 or older has no matchers.
- After one killed sync a redundant link can need a second rerun to be cleaned up.
