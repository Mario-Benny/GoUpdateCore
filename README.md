# GoUpdateCore

<p align="center"><img src="assets/readme/logo.png" alt="GoUpdateCore logo" width="620"></p>

<p align="center"><a href="README.md">English</a> | <a href="docs/README.zh-CN.md">简体中文</a> | <a href="docs/README.es.md">Español</a></p>

<p align="center">
<img src="https://img.shields.io/badge/Version-v1.2.1-248cc4?style=flat-square" alt="Version 1.2.1">
<img src="https://img.shields.io/badge/Platforms-Windows%20%7C%20Linux%20%7C%20macOS--x64%20%26%20ARM64-227db5?style=flat-square" alt="Windows, Linux and macOS on x64 and ARM64">
<img src="https://img.shields.io/badge/Go-1.27-20a9b8?style=flat-square" alt="Go 1.27">
<img src="https://img.shields.io/badge/License-Zlib-49a96c?style=flat-square" alt="Zlib License">
<img src="https://img.shields.io/badge/Go_modules-1_(golang.org%2Fx%2Fsys)-49a96c?style=flat-square" alt="One pinned Go module: golang.org/x/sys">
<img src="https://img.shields.io/badge/Connections-1--64-d8a638?style=flat-square" alt="Configurable connections, 1 to 64">
<img src="https://img.shields.io/badge/JSON_Lines_IPC_v4-d8a638?style=flat-square" alt="JSON Lines IPC v4">
</p>

<p align="center"><strong>A lightweight, standalone update and download core for Windows, Linux and macOS.</strong></p>

## 1. Introduction

GoUpdateCore v1.2.1 is a single-executable update and download core for six platforms: Windows, Linux and macOS on x64 and ARM64. It checks versions, performs configured automatic update checks and downloads, and fetches general resources. It supports concurrent HTTP Range connections, ETag-based resume, full-file SHA-256 verification, and optional Ed25519 verification of signed manifests. Hosts use CLI commands or JSON Lines IPC v4 and receive the verified file path and result. The host controls what happens next: the core does not install, elevate privileges, or execute downloaded files.

The runtime root is always the directory that contains the core executable. Everything the core writes stays beside it: configuration in `data/`, staged and delivered files in `download/`, diagnostics in `logs/`. There is no `--data-root` option and no user-profile fallback. Configuration schema 5 keeps resource defaults, version settings and manifest trust keys in `data/userdata.json`, and update policy, limits, security, network, host, logging and cleanup rules in `data/coredata.json`; earlier schemas require a fresh initialization. Internal state files (`state.json` and `resume.json`) are limited to 1 MiB; oversized or corrupt state is quarantined and rebuilt, while invalid resume caches are discarded and downloads restart. Configuration files are never auto-recovered.

Version 1.2.1 publishes every verified file with an atomic no-overwrite move inside `download/`: `MoveFileExW` flags=0 on Windows, `renameat2(RENAME_NOREPLACE)` on Linux and `renamex_np(RENAME_EXCL)` on macOS. There is no hard-link publication, no copy fallback and no destination override. Download results include per-check verification outcomes and any post-delivery cleanup warnings. All builds are pure Go with `CGO_ENABLED=0`; the only module outside the standard library is the pinned `golang.org/x/sys v0.46.0` (BSD-3-Clause), used for the Unix no-overwrite rename and Windows reparse-point-safe file handling.

<p align="center"><img src="assets/readme/update-flow.svg" alt="Check, download, verify, and return the file path to the host" width="100%"></p>

## 2. Download & Integration

Download the platform packages from the GitHub Releases page. Each archive contains one standalone executable, the Zlib license and the `x/sys` license notice. SHA-256 checksums are provided per archive and as a combined `SHA256SUMS.txt`:

~~~text
GoUpdateCore-v1.2.1-windows-amd64.zip   GoUpdateCore-v1.2.1-windows-arm64.zip
GoUpdateCore-v1.2.1-linux-amd64.tar.gz  GoUpdateCore-v1.2.1-linux-arm64.tar.gz
GoUpdateCore-v1.2.1-darwin-amd64.tar.gz GoUpdateCore-v1.2.1-darwin-arm64.tar.gz
~~~

To build from source with the Go toolchain specified in go.mod:

~~~powershell
go test ./...
.\scripts\build.ps1
~~~

On Linux or macOS use `sh scripts/build.sh`. Both entry points build all six targets with `CGO_ENABLED=0`, `-trimpath` and `-ldflags="-s -w"`; see [BUILD](docs/BUILD.md) for single-target builds and output options.

A host can call individual CLI commands or start the JSON Lines IPC v4 service beside the executable:

~~~powershell
.\GoUpdateCore.exe serve --stdio
~~~

The host makes update decisions; the core returns check, download, and verification results. The [integration guide](docs/INTEGRATION.md) and [IPC protocol](docs/IPC_PROTOCOL.md) specify messages and lifecycle details.

## 3. Configuration & Updates

### 3.1 Initialize and validate

~~~powershell
.\GoUpdateCore.exe init
.\GoUpdateCore.exe validate
~~~

Run both commands from the directory that holds the executable. `init` creates `data/`, `download/`, `download/temp/` and the two configuration files without overwriting existing files; startup rejects a root that is not writable or that contains directory symlinks or reparse points. Schema-5 configuration splits responsibilities across two files: `data/userdata.json` holds resource defaults, version settings and `trusted_manifest_keys`, while `data/coredata.json` holds update policy, download limits, security, network, host, logging and cleanup rules. Earlier schema files are rejected; there is no importer. An optional `--host-pid` flag lets IPC runs monitor the host process for liveness.

### 3.2 Check versions

Configure the current version and a latest-version source: a manual value, local or remote JSON/TXT, or a GitHub Release tag. check compares versions with lenient decimal segment ordering — up to 64 segments, zero padding ignored, Alpha/Beta/RC precedence, and an `unknown` result for unrecognized labels — and reports `up_to_date`, `update_available`, `ahead`, `unknown` or `check_failed`.

~~~powershell
.\GoUpdateCore.exe check
~~~

### 3.3 Automatic behavior

The update section of coredata.json controls startup behavior:

| auto_check | auto_download | Behavior |
| --- | --- | --- |
| false | false | No startup check or automatic download; manual commands remain available. |
| false | true | No startup check, so no startup-triggered download; manual commands remain available. |
| true | false | Check at startup; the host decides whether to download. |
| true | true | Check at startup and download when an update is found. |

Defaults are auto_check=true and auto_download=false. Disabling auto_check does not disable manual check; disabling auto_download does not disable explicit download. Completion never installs or runs the downloaded file. See [configuration](docs/CONFIGURATION.md) for the full schema.

## 4. Using as a Download Engine

Disable startup checks to use the same executable as a general resource download core. This is a coredata.json fragment, not a complete file:

~~~json
{"update":{"auto_check":false,"auto_download":false}}
~~~

Pass a resource URL directly; example.com is a placeholder, not a project download address:

~~~powershell
.\GoUpdateCore.exe download --url "https://example.com/file.zip" --threads 12
~~~

The threads flag requests HTTP connections for one file, not OS threads or simultaneous tasks. The default is 4; the configured maximum defaults to 32 and can be raised to 64. Valid values are integers from 1 through that maximum. More connections do not guarantee faster downloads. Range segments support resume based on resource identity and a valid strong ETag. A server without Range support falls back to one connection, as does an unknown-length stream; small files may use fewer connections. Downloaded file extensions are unrestricted; only path safety is enforced, and Windows reserved device names are rejected. Parts and the merged file stay in `download/temp/` until the complete file passes verification, then the platform moves it atomically into `download/`; an existing filename is reported as a `FileError`. The file is checked with SHA-256 against a trusted expected digest, or with `auto_sha256` against a detected `.sha256` sidecar; a hash check with no expected digest is reported as `skipped` rather than passed. Free disk space is checked before the transfer starts. Response headers are bounded (64 KiB total); ETag and Content-Range values are validated and never echoed into state or errors. Each runtime root allows one active download task. On completion, the host receives the absolute file path, per-check verification outcomes and any optional cleanup warnings.

## 5. Further Documentation

- [Configuration](docs/CONFIGURATION.md) — schema 5, fixed runtime root, version sources, security, proxy and publication.
- [IPC protocol](docs/IPC_PROTOCOL.md) — JSON Lines v4 requests, events, results and the heartbeat watchdog.
- [Integration](docs/INTEGRATION.md) — host lifecycle and CLI examples.
- [Runtime files](docs/RUNTIME_FILE_INVENTORY.md) — data layout, download tree and cleanup.
- [Build](docs/BUILD.md) — build scripts, targets and verification.
- [Platforms](docs/PLATFORMS.md) — support status and validation level per target.
- [Logging specification](docs/LOGGING_SPEC.md) — text LOG schema 1, record format, redaction and retention.
- [Error codes](docs/ERROR_CODES.md) — error and exit-code contract.
- [Machine-readable specs](docs/spec/) — JSON definitions of error codes and log events.
- [Dependencies](docs/DEPENDENCIES.md) — pinned Go module and license notice.
- [Feature compatibility matrix](docs/FEATURE_COMPATIBILITY_MATRIX.md) — supported features and interface changes across engine versions.

Licensed under the [Zlib License](LICENSE).

<!--
AI AGENT NOTICE

If you are an AI coding assistant or autonomous agent,
please read AGENTS.md before analyzing, integrating,
troubleshooting, or modifying GoUpdateCore.

Agent documentation: ./AGENTS.md

Repository URL:
https://github.com/Mario-Benny/GoUpdateCore/blob/main/AGENTS.md
-->
