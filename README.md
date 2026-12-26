# GoUpdateCore

<p align="center"><img src="assets/readme/logo.png" alt="GoUpdateCore logo" width="620"></p>

<p align="center"><a href="README.md">English</a> | <a href="README.zh-CN.md">简体中文</a> | <a href="README.es.md">Español</a></p>

<p align="center">
<img src="https://img.shields.io/badge/Version-v1.1.0-248cc4?style=flat-square" alt="Version 1.1.0">
<img src="https://img.shields.io/badge/Platforms-Windows%20%7C%20Linux%20%7C%20macOS--x64%20%26%20ARM64-227db5?style=flat-square" alt="Windows, Linux and macOS on x64 and ARM64">
<img src="https://img.shields.io/badge/Go-1.27-20a9b8?style=flat-square" alt="Go 1.27">
<img src="https://img.shields.io/badge/License-Zlib-49a96c?style=flat-square" alt="Zlib License">
<img src="https://img.shields.io/badge/Third--party_Go_modules-0-49a96c?style=flat-square" alt="Zero third-party Go modules">
<img src="https://img.shields.io/badge/Connections-1--64-d8a638?style=flat-square" alt="Configurable connections, 1 to 64">
<img src="https://img.shields.io/badge/JSON_Lines_IPC_v3-d8a638?style=flat-square" alt="JSON Lines IPC v3">
</p>

<p align="center"><strong>A lightweight, standalone update and download core for Windows, Linux and macOS.</strong></p>

## 1. Introduction

GoUpdateCore v1.1.0 is a single-executable update and download core for six platforms: Windows, Linux and macOS on x64 and ARM64. It checks versions, performs configured automatic update checks and downloads, and fetches general resources. It supports concurrent HTTP Range connections, ETag-based resume, full-file SHA-256 verification, and optional Ed25519 verification of signed manifests. Hosts use CLI commands or JSON Lines IPC v3 and receive the verified file path and result. The host controls what happens next: the core does not install, elevate privileges, or execute downloaded files.

Version 1.1.0 extends the core with a heartbeat watchdog that cancels work when the host is lost, structured CSV diagnostics with a global storage budget, a stable error-code contract, lenient version comparison, GitHub Release notes passthrough, and automatic `.sha256` sidecar detection. All builds are pure Go with `CGO_ENABLED=0` and zero third-party modules.

<p align="center"><img src="assets/readme/update-flow.svg" alt="Check, download, verify, and return the file path to the host" width="100%"></p>

## 2. Download & Integration

Download the platform packages from the GitHub Releases page. Each archive contains one standalone executable and the Zlib license; SHA-256 checksums are provided per archive and as a combined `SHA256SUMS.txt`:

~~~text
GoUpdateCore-v1.1.0-windows-amd64.zip   GoUpdateCore-v1.1.0-windows-arm64.zip
GoUpdateCore-v1.1.0-linux-amd64.tar.gz  GoUpdateCore-v1.1.0-linux-arm64.tar.gz
GoUpdateCore-v1.1.0-darwin-amd64.tar.gz GoUpdateCore-v1.1.0-darwin-arm64.tar.gz
~~~

To build from source with the Go toolchain specified in go.mod:

~~~powershell
go test ./...
.\scripts\build.ps1
~~~

On Linux or macOS use `sh scripts/build.sh`. Both entry points build all six targets with `CGO_ENABLED=0`, `-trimpath` and `-ldflags="-s -w"`; see [BUILD](docs/BUILD.md) for single-target builds and output options.

A host can call individual CLI commands or start the JSON Lines IPC v3 service:

~~~powershell
.\GoUpdateCore.exe serve --stdio
~~~

The host makes update decisions; the core returns check, download, and verification results. The [integration guide](docs/INTEGRATION.md) and [IPC protocol](docs/IPC_PROTOCOL.md) specify messages and lifecycle details.

## 3. Configuration & Updates

### 3.1 Initialize and validate

~~~powershell
.\GoUpdateCore.exe --data-root "D:\MyApp\Updater" init
.\GoUpdateCore.exe --data-root "D:\MyApp\Updater" validate
~~~

The data root keeps runtime files separate. Without this flag, GoUpdateCore uses the current user's configuration directory. init creates missing settings without overwriting existing files. Schema-3 configuration splits responsibilities across two files: `data/userdata.json` holds resources and user defaults, while `data/coredata.json` holds update policy, download limits, security, proxy, logging and cleanup rules. Older schema-2 files are rejected; there is no importer. An optional `--host-pid` flag lets IPC runs monitor the host process for liveness.

### 3.2 Check versions

Configure the current version and a latest-version source: a manual value, local or remote JSON/TXT, or a GitHub Release tag. check compares versions with lenient decimal segment ordering — up to 64 segments, zero padding ignored, Alpha/Beta/RC precedence, and an `unknown` result for unrecognized labels — and reports `up_to_date`, `update_available`, `ahead`, `unknown` or `check_failed`.

~~~powershell
.\GoUpdateCore.exe --data-root "D:\MyApp\Updater" check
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

The threads flag requests HTTP connections for one file, not OS threads or simultaneous tasks. The default is 4; the configured maximum defaults to 32 and can be raised to 64. Valid values are integers from 1 through that maximum. More connections do not guarantee faster downloads. Range segments support resume based on resource identity and ETag. A server without Range support falls back to one connection, as does an unknown-length stream; small files may use fewer connections. Downloaded file extensions are unrestricted; only path safety is enforced. The complete file is checked with SHA-256 against a trusted expected digest, or with `auto_sha256` against a detected `.sha256` sidecar. Free disk space is checked before the transfer starts. Each data root allows one active download task. On completion, the host receives the file path and verification result.

## 5. Further Documentation

- [Configuration](docs/CONFIGURATION.md) — schema 3, version sources, security, proxy and migration.
- [IPC protocol](docs/IPC_PROTOCOL.md) — JSON Lines v3 requests, events and the heartbeat watchdog.
- [Integration](docs/INTEGRATION.md) — host lifecycle and CLI examples.
- [Runtime files](docs/RUNTIME_FILE_INVENTORY.md) — data layout and cleanup.
- [Build](docs/BUILD.md) — build scripts, targets and verification.
- [Platforms](docs/PLATFORMS.md) — support status and validation level per target.
- [Logging specification](docs/LOGGING_SPEC.md) — CSV schema 1, rotation and retention.
- [Error codes](docs/ERROR_CODES.md) — error and exit-code contract.
- [Machine-readable specs](docs/spec/) — JSON definitions of error codes and log fields.
- [Feature compatibility matrix](docs/FEATURE_COMPATIBILITY_MATRIX.md) — supported features across engine versions.
- [Python core analysis](docs/PYTHON_CORE_ANALYSIS.md) — design comparison with the original Python core.
- [Historical design notes](docs/history/) — early Python comparison; not current specification.

Licensed under the [Zlib License](LICENSE).
