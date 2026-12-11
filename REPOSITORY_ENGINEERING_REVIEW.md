# GoUpdateCore v1.0.0 repository engineering review

Branch: `refactor/repository-structure` (created from `main` at `433d4b0`).
Remote: `https://github.com/Mario-Benny/GoUpdateCore.git` (verified via `git remote`).
Scope: local repository engineering only. No push, no merge, no GitHub Release, no protocol or feature change.

## 1. Baseline

| Item | Result |
| --- | --- |
| Go toolchain | go1.27.4 windows/amd64 |
| Package list | `goupdatecore` (single package) |
| `go test ./... -count=1` baseline | PASS, 82.361s |
| `go test -race ./...` baseline | First attempt exited with code 1 and no output; verbose retry PASS, 106.461s. Treated as a transient environment issue, reproduced PASS in final regression. |
| `go vet ./...` baseline | PASS |
| `gofmt -l .` baseline | `v2_config_test.go` not formatted |
| Git HEAD before work | `433d4b02c081d30175f0cdd14a947366b09f2065` (`优化仓库`) |
| Git status before work | clean |
| Production files | 22 Go files, all `package main` |
| Test files | 30 Go files, 82 test functions |
| Tracked files | 77 |
| Pre-existing root `GoUpdateCore.exe` | 11 MB, version 1.0.0, SHA-256 `cbef52bc06a561dbc31610309b9edddaba0c139266ba9b99ef4f12eaf09c0396`, untracked (ignored) |
| Pre-existing `dist/GoUpdateCore.exe` | 7.3 MB, SHA-256 `f048c70ca1caacebc2a42b219785964f5625b446d10175895ab47304ef8bb54d`, untracked (ignored) |

## 2. Original directory structure (before this round)

```text
GoUpdateCore/
  *.go                      52 Go files, all package main
    config_v2.go, provider_v2.go, workflow_v2.go
    v2_1_*.go, v2_*.go, p0_test.go, p1_range_test.go
  docs/
    CONFIGURATION.md, IPC_PROTOCOL.md, INTEGRATION.md,
    RUNTIME_FILE_INVENTORY.md, PYTHON_CORE_ANALYSIS.md,
    FEATURE_COMPATIBILITY_MATRIX.md
  assets/readme/            logo.png, update-flow.svg
  scripts/                  build_windows.ps1
  testdata/                 three Python signature vectors
  README.md, README.zh-CN.md, README.es.md
  CHANGELOG.md, LICENSE, .gitignore, .gitattributes
```

## 3. Final directory structure

```text
GoUpdateCore/
  *.go                      52 Go files, all package main
    production: main.go, config_v2.go, downloader.go, workflow_v2.go,
                provider_v2.go, ipc.go, proxy.go, publish.go,
                storage.go, storage_windows.go, version_check.go,
                versioning.go, network_security.go, resource.go,
                stream_download.go, clean.go, canonical.go,
                resource_name.go, logging.go, startup.go
    tests: 30 functionally named *_test.go files
  docs/
    CONFIGURATION.md, IPC_PROTOCOL.md, INTEGRATION.md,
    RUNTIME_FILE_INVENTORY.md
    history/
      PYTHON_CORE_ANALYSIS.md
      FEATURE_COMPATIBILITY_MATRIX.md
  assets/readme/            unchanged
  scripts/                  unchanged
  testdata/                 unchanged
  README.md, README.zh-CN.md, README.es.md
  CHANGELOG.md, LICENSE, .gitignore, .gitattributes
  REPOSITORY_ENGINEERING_REVIEW.md
  dist/                     ignored; local release assets from the earlier round
```

## 4. Production source classification

Read each production file and traced call relationships. Classification by responsibility:

| Category | Files |
| --- | --- |
| CLI / application entry | `main.go`, `startup.go` |
| Configuration and initialization | `config_v2.go`, `startup.go` |
| Version detection | `version_check.go`, `versioning.go` |
| Update decision | `version_check.go`, `workflow_v2.go`, `ipc.go` (auto-download scheduling) |
| Resource resolution / GitHub provider | `resource.go`, `provider_v2.go`, `canonical.go` |
| Network and proxy | `network_security.go`, `proxy.go` |
| File download | `downloader.go`, `stream_download.go` |
| State and resume | `storage.go`, `storage_windows.go`, `downloader.go` |
| Publishing and cleanup | `publish.go`, `clean.go`, `resource_name.go` |
| IPC | `ipc.go` |
| Platform adaptation | `storage_windows.go`, `proxy.go` (registry lookup) |
| Common utilities | `logging.go`, `canonical.go`, `resource_name.go`, `versioning.go` |

Dependency direction is one-way: CLI/IPC entry -> config and workflow -> download/provider -> storage/security/platform. No import cycle exists (all files share `package main`).

## 5. Module decision (internal/ evaluation)

Evaluated `config`, `version`, `provider`, `download`, `security`, `ipc`, `platform` candidates against the task criteria. Decision: **do not split into internal packages**.

Reasons:
- All current tests are `package main` and access unexported functions and test seams (`downloadClientFactory`, `metadataClientFactory`, `publishLink`). Splitting would require exporting many symbols and rewriting all 30 test files.
- The dependency direction is already clear within one package; the maintenance benefit does not cover the regression risk and verification cost.
- Single-exe, zero-dependency build is preserved.
- Per the minimum-necessary modularization principle, no empty packages, directories or interfaces were created.

## 6. Source code changes (no behavior change)

- `gofmt -w .`: only `v2_config_test.go` changed formatting (83 lines, 60 insertions / 23 deletions). Test logic and assertions unchanged.
- Four explanatory "why" comments added, no logic touched:
  - `storage_windows.go`: non-blocking task lock vs. blocking state lock semantics.
  - `downloader.go`: integer division assigns remainder bytes to the last Range segment.
  - `ipc.go`: task admission under mutex and `startGate` event ordering.
- No changes to download chunking, file locks, SHA-256, Ed25519, update scheduling, proxy rules, or publishing/overwrite protection.

## 7. Test file renaming and naming cleanup

All 18 files with historical version markers were renamed with `git mv`; all test cases and assertions were kept.

| Original | Renamed |
| --- | --- |
| `v2_1_ipc_test.go` | `ipc_lifecycle_test.go` |
| `v2_1_stream_test.go` | `stream_download_test.go` |
| `v2_1_version_test.go` | `version_check_test.go` |
| `v2_32_resume_test.go` | `resume_concurrency_test.go` |
| `v2_workflow_test.go` | `workflow_test.go` |
| `v2_clean_test.go` | `clean_test.go` |
| `v2_concurrency_test.go` | `download_lock_test.go` |
| `v2_config_test.go` | `config_validation_test.go` |
| `v2_ipc_busy_test.go` | `ipc_busy_test.go` |
| `v2_ipc_test.go` | `ipc_download_result_test.go` |
| `v2_manifest_test.go` | `manifest_signature_test.go` |
| `v2_migration_test.go` | `resume_migration_test.go` |
| `v2_provider_test.go` | `github_release_test.go` |
| `v2_security_test.go` | `network_security_test.go` |
| `p0_test.go` | `download_timeout_test.go` |
| `p1_range_test.go` | `range_validation_test.go` |
| `stability_misc_test.go` | `release_tag_and_lock_test.go` |
| `release_optimization_test.go` | `publish_and_progress_test.go` |

All 35 `TestV2*` / `TestV21*` functions were renamed to behavior-based names (e.g. `TestV21SemanticVersionOrder` -> `TestSemanticVersionOrder`, `TestV2IPCDownloadResultCleanAndNoInstall` -> `TestIPCDownloadResultCleanAndNoInstall`). Shared helpers were renamed too (`configureV21IPC` -> `configureAutoIPC`, `ipcV21Harness` -> `autoIPCHarness`, `startV21IPC` -> `startAutoIPC`) in 15 test files.

No `-test.run` string referenced any renamed function; only `TestStateChild` and `TestDownloadProcessChild` are used by subprocess tests and were not renamed.

Verification: 82 test functions remain; full suite passes after renaming.

## 8. Historical documentation handling

- `docs/PYTHON_CORE_ANALYSIS.md` -> `docs/history/PYTHON_CORE_ANALYSIS.md`
- `docs/FEATURE_COMPATIBILITY_MATRIX.md` -> `docs/history/FEATURE_COMPATIBILITY_MATRIX.md`
- Both files received a header: `Historical reference — not current v1.0.0 specification` plus a note that legacy install/IPC/connection-tier content is not current behavior.
- Original historical content was preserved, not rewritten as current implementation.
- No repository file referenced either document, so no links were broken.
- All three README files gained one documentation-list entry pointing to `docs/history/`; the existing five-chapter structure, logo and badges were untouched.

## 9. Open-source configuration

| Check | Result |
| --- | --- |
| LICENSE | zlib License, SPDX-standard text, copyright line retained |
| CHANGELOG.md | `## 1.0.0` present and accurate |
| .gitignore | ignores `*.exe`, `*.test`, `*.out`, `/dist/`, runtime data; keeps only three `testdata/` fixtures tracked |
| .gitattributes | `* text=auto`, reasonable |
| README release links | point to GitHub Releases page generically, no invented URL |
| Sensitive data | none; only test literal `panic("sensitive-token")` used to verify panic redaction |
| Build script | `scripts/build_windows.ps1` sets CGO_ENABLED=0, GOOS=windows, GOARCH=amd64, builds with `-trimpath -ldflags='-s -w'`, checks exit code |
| EXE in source tree | not tracked |

## 10. CI evaluation

No `.github/workflows/ci.yml` was created. This environment cannot verify a GitHub Actions run, and the task explicitly forbids claiming CI passed without verification. Recommended minimal workflow (not applied):

```yaml
name: ci
on: [push, pull_request]
jobs:
  build:
    runs-on: windows-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
        with:
          go-version-file: go.mod
      - run: gofmt -l .
      - run: go vet ./...
      - run: go test ./... -count=1 -timeout 300s
      - run: go test -race ./... -count=1 -timeout 300s
      - run: go build -trimpath -ldflags="-s -w" -o GoUpdateCore.exe .
```

It should not publish releases, upload EXE assets, or add a passing badge until verified.

`CONTRIBUTING.md` and `SECURITY.md` were not created: there is no concrete contribution rule or security reporting channel to document yet, and template files would add noise.

## 11. Full regression results

| Command | Result |
| --- | --- |
| `gofmt -l .` | PASS, no files listed |
| `go list ./...` | `goupdatecore` |
| `go test ./... -count=1 -timeout 300s` | PASS, 83.204s |
| `go test -race ./... -count=1 -timeout 300s` | PASS, 96.845s |
| `go vet ./...` | PASS |
| `go build -trimpath -ldflags='-s -w'` (Windows amd64) | PASS, `GoUpdateCore.exe` 7.3 MB, version `1.0.0` |
| New EXE SHA-256 | `cfdd79b68380a3c15414a155eb5256ea7aa78cd290666804f3942e55078a86ee` |
| Baseline `dist/` EXE SHA-256 | `f048c70ca1caacebc2a42b219785964f5625b446d10175895ab47304ef8bb54d` |

Binary hash difference: expected. The `dist/` binary was built from an earlier source snapshot; this round renamed test files, formatted `v2_config_test.go`, and added comments, all of which change build inputs. A controlled experiment removing the four new comments still produced a third hash (`3fa7b439a4c70c94996917fb0e2e149337858099e487bf307873c48a6b0264ce`), confirming the comments alone are not the cause. Functional behavior is unchanged and verified below.

## 12. Runtime behavior verification

Manually verified with the rebuilt EXE:

| Check | Result |
| --- | --- |
| `version` | `1.0.0` |
| `init` | created schema-2 templates |
| `init` no-overwrite | existing `userdata.json` marker preserved |
| `validate` | `{"valid":true,"version":"1.0.0"}` |
| IPC `get_version` | `engine_version":"1.0.0"`, `protocol_version":2` |
| `clean --dry-run` | `{"paths":[],"bytes":0,"dry_run":true}` |

Covered by the passing 82-test suite (not separately hand-run):

- `download --threads 12` and custom thread boundaries (`custom_threads_test.go`, `workflow_test.go`, `resume_concurrency_test.go`)
- check states and automatic check/download (`version_check_test.go`, `ipc_lifecycle_test.go`)
- single active download and cross-process locks (`download_lock_test.go`, `download_process_test.go`)
- SHA-256 and Ed25519 verification (`downloader_test.go`, `github_release_test.go`, `canonical_test.go`, `python_vector_test.go`)
- cancellation, retry, Range fallback, resume (`download_timeout_test.go`, `range_validation_test.go`, `resume_migration_test.go`, `reliability_test.go`)
- clean behavior (`clean_test.go`)
- no install / no UAC / no execution of downloaded files (`ipc_download_result_test.go`, config validation tests)

Not in scope: Linux/macOS compatibility was neither developed nor claimed.

## 13. Remaining issues

1. The `dist/` assets are from the earlier round and no longer match current source. They are ignored by Git and were not republished. If a Release is prepared later, rebuild and regenerate `dist/GoUpdateCore.exe.sha256`.
2. The first `-race` baseline attempt exited with code 1 silently; a verbose retry and the final regression both passed. No further action needed, but noted for transparency.
3. No CI workflow is active; only a proposal is included above.
4. Git working tree contains uncommitted changes on `refactor/repository-structure`, as required for human review.
5. Product version remains `1.0.0`; `protocol_version:2` and `schema_version 2` are external contracts and were preserved.

## 14. Public interface

No public CLI command, parameter, IPC message, event, error code, schema version or JSON field was changed. Test-only names changed. No exported Go API was introduced (package remains `main`).

## 15. Git status and uncommitted changes

Branch `refactor/repository-structure`, created from `main` at `433d4b0`. Nothing committed, pushed, merged or released in this round.

Summary of working-tree changes:

- Modified: `README.md`, `README.zh-CN.md`, `README.es.md`, `downloader.go`, `ipc.go`, `storage_windows.go`
- Renamed with content changes: 16 test files and 2 history docs (`RM`)
- Renamed without content changes: `p0_test.go`, `p1_range_test.go`, `release_optimization_test.go`, `stability_misc_test.go` (`R`)
- Modified in place after helper-name replacement: `custom_threads_test.go`
- New untracked files: `REPOSITORY_ENGINEERING_REVIEW.md`

No `git reset --hard`, force push, remote branch deletion, or overwrite of user changes was performed.

## 16. Next steps

1. Review this working tree; if acceptable, commit on `refactor/repository-structure`.
2. Optionally add the proposed minimal CI workflow and verify it on GitHub before adding any badge.
3. Before any future Release, rebuild `dist/GoUpdateCore.exe` from the reviewed source and regenerate its checksum.
4. Do not merge into `main` automatically; this report does not constitute merge approval.

## Verdict

READY FOR REVIEW
