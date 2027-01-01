# AGENTS.md

This document is for AI coding assistants, automation tools and autonomous agents
that analyze, integrate, operate, troubleshoot or modify GoUpdateCore. It
describes the actual v1.2.1 repository contract. When this file and the detailed
specifications under `docs/` disagree, treat the source code and the
machine-readable specifications as authoritative and update this file.

## 1. Project Overview

GoUpdateCore is a lightweight, standalone update-check and download core for
Windows, Linux and macOS. It is written in Go (module `goupdatecore`, Go 1.27)
and builds as one self-contained executable with `CGO_ENABLED=0`.

Core responsibilities:

- Check versions from manual values, local or remote JSON/TXT files, or GitHub
  Release tags, and return a structured comparison result.
- Perform configured startup checks and downloads, or run explicit CLI / IPC
  tasks.
- Download files over concurrent HTTP Range connections with ETag-based resume,
  retry with bounded backoff and single-connection fallback when needed.
- Verify integrity with full-file SHA-256 and optional Ed25519 verification of
  signed manifests, then publish the verified file atomically.
- Return the verified absolute file path and structured results to the host.

Integration model: the executable is embedded beside a host application. The
host communicates through CLI commands or a JSON Lines IPC service on stdio.
The host owns all update policy and post-download behavior.

The core explicitly does **not** install, execute, extract, elevate privileges
or restart the host. It never launches downloaded files.

Current contracts: product version `1.2.1`, configuration schema `5`, IPC
`protocol_version` `4`, text LOG schema `1`, download state schema `2`, signed
manifest schema `1`.

## 2. Architecture and Runtime Layout

The runtime root is always the directory containing the running executable,
resolved with `os.Executable()`. It is independent of the caller's working
directory. There is no `--data-root` option, no user-profile fallback and no
directory override.

~~~text
GoUpdateCore/
├── GoUpdateCore(.exe)
├── data/
│   ├── userdata.json
│   └── coredata.json
├── download/
│   ├── temp/
│   ├── state.json
│   └── delivered files
└── logs/
    └── *.log
~~~

Directory responsibilities:

- `data/` — the two configuration files described in Section 3.
- `download/` — delivered files plus lock files `.download.lock` and
  `.state.lock`; `download/state.json` holds schema-2 download state.
- `download/temp/` — Range parts (`part_00.part` … `part_63.part`),
  `resume.json` and `merged.tmp` under `task_<id>/` directories while a
  transfer is in progress.
- `logs/` — one optional UTF-8 text log per process.

Internal state files (`state.json`, `resume.json`) are capped at 1 MiB. Writes
reject an oversized serialized state before replacing the file. Oversized or
corrupt `state.json` is quarantined under the state lock and rebuilt; oversized,
corrupt or invalid-ETag `resume.json` is treated as an invalid cache and may be
cleaned or restarted. Configuration files are never auto-quarantined or
recovered.

Initialization rules: run `init` beside the executable. It creates `data/`,
`download/`, `download/temp/` and the two configuration files, and never
overwrites existing files. Logs and state files are created on demand. Startup
rejects an unwritable runtime root or a symbolic link / Windows reparse point in
a runtime directory with `FileError`. Keep the runtime tree private, writable
and on a single filesystem. Unsupported filesystems return an explicit error.

## 3. Configuration Contract

Both `data/userdata.json` and `data/coredata.json` are UTF-8 JSON objects that
require `schema_version: 5` and are limited to 1 MiB each. Unknown fields,
invalid types and out-of-range values fail validation. Earlier configuration
schemas are rejected; there is no importer — start from a fresh `init`. See
[the configuration specification](docs/CONFIGURATION.md) for every field,
range and default.

### 3.1 `data/userdata.json`

Holds per-user defaults and trust material:

- `defaults` — `url` or `manifest_url` (mutually exclusive), `filename`,
  `asset_pattern` (one GitHub asset glob), `target_version`,
  `expected_sha256` (64 hexadecimal characters) and optional `threads`
  (1 through `download.max_threads`).
- `trusted_manifest_keys` — object mapping key IDs to Base64 Ed25519 public
  keys of 32 bytes; default `{}`.
- `version` — `current_version`, `latest_version`, `location` (empty strings),
  `source` (`manual`) and `json_key` (`version`).

### 3.2 `data/coredata.json`

Holds machine and policy settings:

- `update` — `auto_check` (default `true`), `auto_download` (default `false`).
  If auto download is enabled, a manual or startup check with
  `update_available` and one resolved resource can trigger a download.
- `download` — `max_threads` (32, range 1–64), `default_threads` (4),
  `retry_count` (3, range 0–10 extra attempts), `max_file_size_mb` (2048).
  One active transfer per runtime root.
- `security` — `require_https` (`true`), `require_sha256` (`false`),
  `auto_sha256` (`false`), `verify_etag` (`true`), `signature_required`
  (`false`, manifest only), `allow_private_hosts` (`false`), `allowed_hosts`
  (`[]`; exact host names, including redirect hosts).
- `network` — `proxy_mode` (`system`), `proxy_url`, `user_agent`,
  `connect_seconds` (10), `header_seconds` (15), `metadata_seconds` (30),
  `stall_seconds` (15).
- `host` — `heartbeat_seconds` (0 disables; range 0–3600), `write_seconds` (5);
  IPC only.
- `logging` — `enabled` (`true`), `delete_on_success` (`true`),
  `remove_info_on_failure` (`true`), `record_heartbeat` (`true`),
  `console_output` (`false`).
- `cleanup` — `clear_state_on_success` (`true`), `clear_temp_on_success`
  (`true`). Cancelled and failed transfers keep recovery data. When
  `clear_temp_on_success` is true, a new download also sweeps task caches that
  are reliably proven already delivered after an interrupted post-publish
  cleanup; a missing `state.json` or a cache without a valid recorded SHA-256
  is never proof.

### 3.3 Sources and precedence

Explicit task fields (CLI flags or IPC task parameters) override values from
`userdata.json`; `userdata.json` provides defaults for `coredata.json` limits
and policy. Changing `url`, `target_version`, `asset_pattern` or `manifest_url`
clears the inherited expected digest, so the digest must be supplied again for
the new resource. CLI flags use hyphens for underscores. There is no
destination path or directory override: files are always delivered under
`download/`, and a filename must be a single safe basename.

### 3.4 When configuration changes take effect

There is no `reload` command and no hot-reload protocol:

- Each CLI invocation reads both configuration files when it starts.
- The IPC server reloads both files for every accepted `check` or `download`
  request, so task parameters, policy, digest requirements and logging choices
  for the next task take effect without restarting the process.
- A task already running when a file changes keeps using the configuration
  snapshot taken when it started.
- `host.heartbeat_seconds` and `host.write_seconds` are read when the IPC
  session starts; changing them requires restarting the IPC session.
- `update.auto_check` is evaluated at startup, so a change takes effect on the
  next process start. `update.auto_download` is evaluated for each completed
  check.
- One runtime root runs at most one active download task. Concurrent requests,
  including `clean`, receive the normal `Busy` feedback instead of parallel
  work.

## 4. CLI and IPC Integration

### 4.1 CLI commands

~~~text
GoUpdateCore version [--json]
GoUpdateCore init
GoUpdateCore validate
GoUpdateCore check   [--current-version ...] [--latest-version ...] [--version-source ...]
GoUpdateCore download --url <url> [--threads N] [--expected-sha256 <hex>] [--filename <name>]
GoUpdateCore clean   [--dry-run] [--all]
GoUpdateCore serve --stdio [--host-pid <pid>]
~~~

`version` prints the bare version by default and a structured identity object
with `--json` (`engine_name`, `engine_version`, `protocol_version`,
`config_schema`, `log_schema`, `platform`, `arch`).

Task flags: `--url`, `--filename`, `--asset-pattern`, `--threads`,
`--current-version`, `--target-version`, `--expected-sha256`,
`--manifest-url`, `--latest-version`, `--version-source`,
`--version-location`, `--version-json-key`. `check` and `download` print JSON
to stdout; CLI progress goes to stderr. Exit codes: `0` completed command or
orderly IPC shutdown, `1` CLI runtime failure, `2` usage or configuration
failure, `3` busy CLI operation, `4` IPC host loss. Inspect the JSON result
even on exit `0` for `check_failed`, `unknown` or a failed automatic transfer.

Configuration and usage failures on CLI and IPC share one diagnostic contract:
`ConfigNotInitialized`, `ConfigMissing`, `ConfigInvalidJSON`, `ConfigInvalid`,
`ConfigSchemaMismatch`, `ConfigReadFailed` (category `config`) and `ValueError`
for frame or explicit task-input constraints, each with `code`, `category`,
`retryable`, `http_status` and `message`.

### 4.2 JSON Lines IPC v4

Start `serve --stdio` beside the executable. Read stdout continuously. Each
UTF-8 request ends with LF and fits within 1 MiB including LF. A non-empty
`request_id` is limited to 128 bytes. Every frame carries `protocol_version`
`4` and an increasing `seq`. Route frames by `type` before `request_id`, since
events can share the originating ID.

Example:

~~~json
{"protocol_version":4,"type":"request","request_id":"a","command":"check","params":{"current_version":"1.0","latest_version":"1.1"}}
{"protocol_version":4,"type":"request","request_id":"b","command":"heartbeat"}
{"protocol_version":4,"type":"request","request_id":"c","command":"shutdown"}
~~~

The successful `ready` event reports `ready`, `engine_name` (`GoUpdateCore`),
`engine_version` (`1.2.1`), `protocol_version` (`4`), `config_schema` (`5`),
`log_schema` (`1`), `commands`, `capabilities` and `auto_check`. A failed
startup always reports `ready=false` with a structured `error` object and
exits with code `2`; the legacy `reason` string is not emitted. Commands:
`get_version`, `heartbeat`, `check`, `download`, `get_status`, `cancel`,
`clean`, `shutdown`. `get_version` returns the same structured identity object
as `version --json`. At most one active `check` and one active `download` may
run at a time; a second concurrent request of the same command is rejected
with `Busy`.

A request whose `protocol_version` is missing or other than `4` receives
`ProtocolMismatch` (category `protocol`) with an additional integer
`supported_protocol_version` field. There is no automatic protocol downgrade
and no legacy compatibility layer. Malformed frames, unknown commands and
invalid task parameters receive `ValueError`; configuration failures use the
dedicated configuration codes above.

Task lifecycle: `check`/`download` receive `accepted` and `task_id` before
task events. Events include `version_check_result`, `auto_check_started`,
`auto_download_started`, `auto_download_skipped`, `download_connections`,
`download_downgraded`, `retry`, `progress`, `task_finished` and `shutdown` on
host loss. Progress is throttled around 150 ms. A task ends once as
`completed`, `failed` or `cancelled`.

A completed download result contains the absolute path under the executable's
`download/` directory, `size`, `status`, calculated `sha256`,
`expected_sha256` when supplied, `expected_hash_present`,
`expected_hash_matched`, `requested_threads`, `actual_threads`, optional
`downgrade_reason` and `resume_reset_reason`, a `verification` object
(`size`, `sha256`, `manifest_signature`), optional post-delivery `warnings`
(`cache_cleanup_failed`, `state_update_failed`, `state_cleanup_failed`) and a
`resource` object (`hash_source`, `signature_verified`, optional
`trusted_key_id`). Task parameters omit destination and all directory
overrides.

Host lifecycle: when `host.heartbeat_seconds` is enabled, send `heartbeat` more
frequently than that interval. Optional `--host-pid` identifies the monitored
host process. EOF, input failure, stalled or broken stdout, heartbeat expiry
and confirmed process exit cancel active work; on Windows only a confirmed
exit terminates IPC. Recovery data and completed files are preserved.

See [the IPC protocol](docs/IPC_PROTOCOL.md) for full frames and [the
integration guide](docs/INTEGRATION.md) for host examples.

## 5. Download and Verification

- **Concurrency**: `--threads` / `threads` requests HTTP connections for one
  file, not OS threads or simultaneous tasks. Default `4`; configured maximum
  defaults to `32` and may be raised to `64`. More connections do not guarantee
  faster downloads. Small files may use fewer connections.
- **Resume**: Range segments resume from `download/temp/task_<id>/` only when
  size, resource identity, part layout and a valid strong ETag all match. Weak,
  malformed or overlong ETag values are ignored for `If-Range` and never
  persisted. A server without Range support, an unknown-length stream or an
  identity change falls back to or restarts a single connection.
- **Response bounds**: HTTP response headers are capped at 64 KiB total.
  `Content-Range` is parsed with a fixed grammar (no echo of raw header text in
  errors), ETag values are limited to 256 bytes and must be a quoted strong
  validator, and download state is limited to 1 MiB. Oversized or malformed
  header values cannot pollute `state.json` or be reused for resume.
- **One task**: each runtime root allows one active download task.
- **Safe part handling**: temporary parts and `merged.tmp` are opened through a
  platform no-follow helper without `O_TRUNC`/`CREATE_ALWAYS`: Unix uses
  `O_NOFOLLOW` plus `fstat` (regular file, link count 1), Windows uses
  `CreateFile` with `FILE_FLAG_OPEN_REPARSE_POINT` and
  `GetFileInformationByHandle` (regular, non-reparse, non-directory, link
  count 1) plus `GetFileType`. Truncation happens through the verified handle
  only after these checks, so rejected links, directories or reparse points are
  never truncated or modified. Existing resume parts are opened without
  `O_EXCL` or immediate truncation so partial data is preserved on failure; no
  hard links are created or relied upon. Internal state reads use a read-only,
  no-follow, handle-validated opener, never a writable one.
- **SHA-256**: the complete file is checked in `download/temp/` against a
  trusted expected digest. With `auto_sha256`, a `.sha256` sidecar is probed
  for direct URLs or resolved from the same GitHub Release. Conflicting hashes
  fail. With `require_sha256=true`, a missing expected digest is rejected
  before transfer, including unknown-length streams; when hash checking is
  disabled by policy, delivery may proceed and `verification.sha256` is
  `skipped`.
- **Ed25519**: manifest schema 1 carries `version` and an `installer` object
  (`name`, `url`, `size`, `sha256`); the `signature` object carries
  `algorithm` (`ed25519`), `key_id` and a Base64 value over the compact sorted
  UTF-8 JSON excluding `signature`. A present invalid signature always fails.
  A calculated hash alone does not authenticate the source.
- **Address filtering**: URL literal hosts and resolved direct-connection
  addresses share one blocked-address policy: private, loopback, link-local,
  unspecified, multicast, shared address space `100.64.0.0/10`, benchmarking
  `198.18.0.0/15` and IETF protocol assignments `192.0.0.0/24` (the globally
  reachable anycast addresses `192.0.0.9` and `192.0.0.10` are allowed).
  `allow_private_hosts=true` is the explicit opt-out for trusted private
  environments. The three proxy modes, local-proxy usage and remote-DNS trust
  boundaries of proxies remain unchanged.
- **Delivery**: free space is checked before the transfer. The Range engine
  budgets missing bytes plus the merged file; unknown-length streams check
  remaining space before transfer and then in bounded batches while enforcing
  `max_file_size_mb`. Parts and the merged file stay under `download/temp/`.
  After verification, the platform moves the file atomically into `download/`
  without overwrite: `MoveFileExW` flags=0 on Windows,
  `renameat2(RENAME_NOREPLACE)` on Linux and `renamex_np(RENAME_EXCL)` on
  macOS. An existing filename returns `FileError`; there are no hard links, no
  copy fallback and no overwrite replacement.
- **Cleanup**: on success, state and temp files are cleared according to
  `cleanup` settings; cancelled and failed transfers retain recovery data.
  Default `clean` also removes complete Range caches only when they are
  reliably proven already delivered (`resume.json` valid with a strong ETag,
  `merged.tmp` absent, every part complete at its exact boundary, matching
  final file under `download/` with equal size, and the recorded SHA-256
  verified against the file digest). A missing `state.json` or the absence of a
  recorded SHA-256 is never used as proof; such caches are kept for resumable
  use and may be removed explicitly with `clean --all`. `clean` / `clean --all`
  also recover an oversized or corrupt internal `state.json` and invalid
  `resume.json` without failing on a single damaged cache file. Before a new
  download starts the same sweep runs automatically only when
  `cleanup.clear_temp_on_success` is true. Final files in `download/` are never
  deleted. Cleanup failures after a successful delivery return warnings while
  the task remains `completed`.
- **Outcome reporting**: `verification.size` is always `passed`. SHA-256 and
  manifest signature are `passed` when verified and `skipped` when not used
  (no expected digest, or unsigned manifest allowed by policy). Never treat
  `skipped` as `passed`.

See [configuration](docs/CONFIGURATION.md) and [runtime files](docs/RUNTIME_FILE_INVENTORY.md).

## 6. Logging and Diagnostics

GoUpdateCore 1.2.1 uses text **LOG schema 1**: one UTF-8 `.log` file per
process under `logs/` beside the executable. There is no CSV log, no rotation,
no asynchronous queue and no per-task log file.

- File name: `YYYYMMDDHHmmssSSS.log` in local time; on exclusive-create
  collision the suffix `-1`, `-2`, … is appended before `.log`; permissions
  `0600`.
- Record format, one record per LF-terminated line:

  ~~~text
  timestamp | level | event | message | detail
  ~~~

  The fifth field and its preceding ` | ` are omitted when `detail` is empty.
  `timestamp` uses `2006-01-02T15:04:05.000-07:00` local time with numeric
  offset. `level` is fixed by the event code and is `INFO`, `WARN` or `ERROR`;
  `message` is a fixed English sentence; `detail` is optional supplementary
  text. Unknown event codes are emitted as
  `ERROR | INTERNAL_ERROR | Internal core error`.
- Writes: every emit opens, appends and closes the log so no long-lived Windows
  handle blocks removal. `console_output` mirrors records to stderr; stdout
  carries only JSON Lines IPC.
- Redaction and escaping: `detail` is sanitized with structured redaction so
  diagnostic context survives. URLs keep their scheme and safe host with
  optional port and replace userinfo, path, query and fragment with
  `/<redacted>` (for example `https://example.com:8443/[redacted]`). `Bearer`
  keeps the keyword; `Cookie`/`Set-Cookie` values are replaced. Sensitive
  key/value pairs keep key and separator while the value becomes `[redacted]`
  (authorization and proxy authorization, token variants, API keys, passwords
  and passphrases, secrets, signatures and signed-URL credential fields, user
  names). Structured field redaction runs before generic text escaping and
  consumes quoted values (including escaped quotes) and unquoted values
  containing spaces, pipes or punctuation as one value, stopping at a known
  diagnostic field boundary. Non-sensitive fields such as `code=NetworkError`,
  `stage=...`, `attempt=2`, `status=503` and `retryable=true` are preserved.
  The detail is then capped at 1024 runes with `...`; invalid UTF-8 becomes U+FFFD;
  backslash, pipe, line breaks, tabs and control characters are escaped so one
  record stays on one physical line and cannot forge fields. Treat every log
  line as untrusted text.
- Retention: `enabled`, `delete_on_success`, `remove_info_on_failure`,
  `record_heartbeat` and `console_output` control behavior. Retention is
  applied only on orderly exit; a crash or forced termination leaves the log
  intact.

Canonical event groups: process and configuration (`CORE_STARTED`,
`CONFIG_LOADED`, `CORE_START_FAILED`, `CONFIG_INVALID`, `CORE_EXITED`,
`INVALID_INPUT`, `INTERNAL_ERROR`), host and IPC (`HOST_CONNECTED`,
`HOST_DISCONNECTED`, `HOST_LOST`, `HOST_CONNECTION_FAILED`,
`HOST_MONITOR_UNAVAILABLE`, `HEARTBEAT_*`), version check (`CHECK_STARTED`,
`UPDATE_AVAILABLE`, `NO_UPDATE`, `CHECK_FAILED`, `INVALID_DATA`,
`VERSION_UNAVAILABLE`, `VERSION_NOT_COMPARABLE`), download (`DOWNLOAD_*`,
`CONNECTION_DOWNGRADED`, `API_RATE_LIMITED`, `NETWORK_ERROR`,
`PROXY_FAILED`), verification and publication (`VERIFICATION_PASSED`,
`VERIFICATION_FAILED`, `SIGNATURE_FAILED`, `DISK_FULL`, `FILE_ERROR`,
`TARGET_ALREADY_EXISTS`) and storage (`CACHE_CLEANED`, `CLEANUP_FAILED`,
`STATE_CORRUPTED`).

Diagnostics guidance: classify failures from structured IPC error `code` /
`category` fields, `retryable` and `http_status`, and from stable LOG event
codes — not from free-form message matching. External message text never
decides the category. Do not evaluate formulas, run commands or render
untrusted markup from log lines.

References: [logging specification](docs/LOGGING_SPEC.md),
[log schema JSON](docs/spec/log_schema.json),
[error codes](docs/ERROR_CODES.md) and
[error codes JSON](docs/spec/error_codes.json).

## 7. Platform Support and Dependencies

Targets and validation status:

| Target | Package | Validation |
| --- | --- | --- |
| windows/amd64 | ZIP | Native tests and smoke test |
| windows/arm64 | ZIP | Cross-build and test compilation |
| linux/amd64 | tar.gz | Cross-build and test compilation |
| linux/arm64 | tar.gz | Cross-build and test compilation |
| darwin/amd64 | tar.gz | Cross-build and test compilation |
| darwin/arm64 | tar.gz | Cross-build and test compilation |

Cross-build and test compilation verify platform-specific references only; they
do not exercise runtime behavior. Only native execution evidence counts as
native validation. Do not describe cross-compiled targets as natively verified.

Build principles: all targets use `CGO_ENABLED=0` and pure Go. The only module
outside the standard library is `golang.org/x/sys v0.46.0` (BSD-3-Clause).
Linux uses `unix.Renameat2` with `RENAME_NOREPLACE` and `unix.Open` with
`O_NOFOLLOW` plus `unix.Fstat`; macOS uses `unix.RenamexNp` with `RENAME_EXCL`
and the same no-follow pattern; Windows uses `windows.CreateFile` with
`FILE_FLAG_OPEN_REPARSE_POINT`, `GetFileInformationByHandle` and `GetFileType`
from `x/sys/windows` alongside standard-library system calls. Part truncation
is performed on the verified handle after the type/link/reparse checks, and
state reads use a read-only no-follow handle-checked path on every platform.

Platform primitives:

- Windows: `LockFileEx`, `OpenProcess` + `WaitForSingleObject`,
  `GetDiskFreeSpaceExW`, `MoveFileExW` flags=0, reparse-point-safe
  `CreateFile` / handle inspection for part files, Windows filename rules
  (reserved device names `CON`, `NUL`, `AUX`, `PRN`, `COM1`–`COM9`,
  `LPT1`–`LPT9`, `CONIN$`, `CONOUT$` and their case, extension,
  trailing-dot/space and superscript-digit variants are rejected at resource
  validation); system proxy reads environment variables then the current user's
  Internet Settings and honors `ProxyOverride`; PAC is unsupported.
- Linux: `flock`, signal 0, `statfs`, `renameat2(RENAME_NOREPLACE)`, Unix
  no-follow part opening, Unix filename rules; system proxy reads environment
  variables and honors `NO_PROXY` / `no_proxy`.
- macOS: `flock`, signal 0, `statfs`, `renamex_np(RENAME_EXCL)`, Unix
  no-follow part opening, Unix filename rules; system proxy reads environment
  variables and honors `NO_PROXY` / `no_proxy`.

Licensing: the project is licensed under the Zlib License (`LICENSE`); the
`x/sys` dependency retains its BSD-3-Clause license, whose text is recorded in
[dependencies](docs/DEPENDENCIES.md). The build driver includes it as
`x-sys-LICENSE.txt` in every platform package.

See [platform status](docs/PLATFORMS.md) and [build](docs/BUILD.md).

## 8. Build and Test

Requirements: Go 1.27 toolchain (verified with Go 1.27.4 on Windows amd64),
with `go.mod` and `go.sum` in the repository root. No extra scripting runtime,
packer or C toolchain is required.

Build commands:

~~~powershell
.\scripts\build.ps1
.\scripts\build.ps1 -TargetOS linux -Arch arm64 -OutDir dist-one
.\scripts\build_windows.ps1 -OutDir dist-windows
~~~

~~~sh
sh scripts/build.sh
sh scripts/build.sh -os darwin -arch amd64 -out dist-one
go run -buildvcs=false ./scripts/build.go -os windows -arch arm64 -out dist-one
~~~

Both entry points call the same Go driver (`scripts/build.go`). It sets
`CGO_ENABLED=0`, `GOOS` and `GOARCH` per child, passes `-buildvcs=false`,
`-trimpath` and `-ldflags="-s -w"`, verifies that `main.go` declares
`const version = "1.2.1"`, and writes raw binaries to `dist/binaries` and
packages to `dist/release` as `GoUpdateCore-v1.2.1-<os>-<arch>` (ZIP on
Windows, tar.gz on Linux and macOS) with adjacent `.sha256` files and
directory-level `SHA256SUMS.txt` files. Every package contains the Zlib
`LICENSE` and `x-sys-LICENSE.txt`.

Format and static checks:

~~~text
gofmt -l .
go vet ./...
~~~

Formatting can be fixed with `gofmt -w .`.

Automated tests:

~~~text
go test ./... -count=1
go test -race ./... -count=1
~~~

Keep the manifest signature fixtures under `validation/` in the checkout.
Compiling a test binary for another `GOOS`/`GOARCH` checks platform-specific
references but does not exercise runtime behavior. Native race testing needs a
supported native race toolchain.

## 9. Development Guardrails

When modifying GoUpdateCore, preserve these long-term principles:

- Keep the core lightweight with one clear responsibility: check, download,
  verify and deliver. It is not an installer or process manager.
- Do not add unnecessary dependencies. The standard library plus the pinned
  `golang.org/x/sys` module is the dependency budget; justify any change.
- Do not add custom runtime directories, directory overrides or a destination
  selection feature. The runtime root stays fixed beside the executable.
- Do not reintroduce hard-link publication, copy fallback or overwrite of an
  existing delivered file. Delivery uses the platform atomic no-overwrite move.
- Do not weaken verification, path safety, host allowlists, redirect checks,
  HTTPS requirements, symlink/reparse-point protections or address filtering.
  Keep existing verification toggles and defaults.
- Do not add automatic protocol downgrade, legacy compatibility layers or
  complex hot reload. One runtime root still runs at most one download task
  and returns normal `Busy` feedback.
- Do not automatically delete delivered final files. Only verified delivered
  orphan caches may be swept, and only according to cleanup settings.
- Do not change the JSON Lines IPC stdout channel into a mixed output stream,
  and do not break the text LOG record format, fixed event codes, levels or
  messages. Keep configuration schema `5`, IPC protocol `4` and LOG schema `1`
  unless a change explicitly requires a new contract.
- Do not add install, execution, extraction, elevation, host restart or
  arbitrary command execution features.
- When changing a public interface, update the matching documents under `docs/`
  (and `docs/spec/*.json` for error codes or log events), the version constants
  and the regression tests together. Configuration schema, IPC protocol, LOG
  schema and download state versions are independent contracts.
- Do not commit, push, create tags or publish releases unless explicitly
  authorized. Do not modify the Zlib license or add extra licensing
  restrictions.

## 10. Documentation Index

- [Configuration](docs/CONFIGURATION.md) — schema 5, runtime root, defaults,
  version sources, security, network, proxy, publication and when changes take
  effect.
- [IPC protocol](docs/IPC_PROTOCOL.md) — JSON Lines IPC v4 commands, events,
  structured errors, results and host watchdog.
- [Integration guide](docs/INTEGRATION.md) — host lifecycle, CLI examples and
  module responsibilities.
- [Logging specification](docs/LOGGING_SPEC.md) — text LOG schema 1, format,
  structured redaction and retention.
- [Error codes](docs/ERROR_CODES.md) — error categories, exit codes and host
  actions.
- [Runtime file inventory](docs/RUNTIME_FILE_INVENTORY.md) — directory layout,
  locks, state and cleanup.
- [Platform support](docs/PLATFORMS.md) — target validation status and platform
  boundaries.
- [Build instructions](docs/BUILD.md) — build scripts, outputs and checksums.
- [Dependencies](docs/DEPENDENCIES.md) — `golang.org/x/sys` usage and license
  notice.
- [Feature compatibility matrix](docs/FEATURE_COMPATIBILITY_MATRIX.md) —
  interface changes and integration actions.
- [Changelog](CHANGELOG.md) — release notes and version changes.
- [Machine-readable specs](docs/spec/) — `error_codes.json` and
  `log_schema.json`.
- [License](LICENSE) — Zlib License.
- [README](README.md) — user-facing overview (English, repository root).
- [README translations](docs/README.zh-CN.md) — Simplified Chinese and
  Spanish [translations](docs/README.es.md) under `docs/`.
