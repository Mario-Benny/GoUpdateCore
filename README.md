# GoUpdateCore

<p align="center"><img src="assets/readme/logo.png" alt="GoUpdateCore logo" width="620"></p>

<p align="center"><a href="README.md">English</a> | <a href="README.zh-CN.md">简体中文</a> | <a href="README.es.md">Español</a></p>

<p align="center">
<img src="https://img.shields.io/badge/Version-v1.0.0-248cc4?style=flat-square" alt="Version 1.0.0">
<img src="https://img.shields.io/badge/Windows-x64-227db5?style=flat-square" alt="Windows x64">
<img src="https://img.shields.io/badge/Go-1.27-20a9b8?style=flat-square" alt="Go 1.27">
<img src="https://img.shields.io/badge/License-Zlib-49a96c?style=flat-square" alt="Zlib License">
<img src="https://img.shields.io/badge/Third--party_Go_modules-0-49a96c?style=flat-square" alt="Zero third-party Go modules">
<img src="https://img.shields.io/badge/Connections-1--64-d8a638?style=flat-square" alt="Configurable connections, 1 to 64">
<img src="https://img.shields.io/badge/JSON_Lines_IPC-d8a638?style=flat-square" alt="JSON Lines IPC">
</p>

<p align="center"><strong>A lightweight, standalone update and download core for Windows.</strong></p>

## 1. Introduction

GoUpdateCore v1.0.0 is a single Windows amd64 executable for version checks, configured automatic update checks and downloads, and general resource downloads. It supports concurrent HTTP Range connections, ETag-based resume, full-file SHA-256 verification, and optional Ed25519 verification of manifests. Hosts use CLI commands or JSON Lines IPC and receive the verified file path and result. The host controls what happens next: the core does not install, elevate privileges, or execute downloaded files.

<p align="center"><img src="assets/readme/update-flow.svg" alt="Check, download, verify, and return the file path to the host" width="100%"></p>

## 2. Download & Integration

Download the v1.0.0 executable `GoUpdateCore.exe` and its checksum `GoUpdateCore.exe.sha256` from the GitHub Releases page. To build from source on Windows amd64 with the Go toolchain specified in go.mod:

~~~powershell
go test ./...
.\scripts\build_windows.ps1
.\GoUpdateCore.exe version
~~~

A host can call individual CLI commands or start the JSON Lines IPC service:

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

The data root keeps runtime files separate. Without this flag, GoUpdateCore uses the current user's Windows configuration directory. init creates missing settings without overwriting existing files. data/userdata.json holds resources and user defaults; data/coredata.json holds update policy, download limits, security, and proxy rules.

### 3.2 Check versions

Configure the current version and a latest-version source: a manual value, local or remote JSON/TXT, or a GitHub Release tag. check uses SemVer ordering, including prereleases.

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

The threads flag requests HTTP connections for one file, not OS threads or simultaneous tasks. The default is 4; the configured maximum defaults to 32 and can be raised to 64. Valid values are integers from 1 through that maximum. More connections do not guarantee faster downloads. Range segments support resume based on resource identity and ETag. A server without Range support falls back to one connection, as does an unknown-length stream; small files may use fewer connections. The complete file is checked with SHA-256, and a trusted expected digest can be configured. Each data root allows one active download task. On completion, the host receives the file path and verification result.

## 5. Further Documentation

- [Configuration](docs/CONFIGURATION.md) — schema, version sources, security, and migration.
- [IPC protocol](docs/IPC_PROTOCOL.md) — JSON Lines requests and events.
- [Integration](docs/INTEGRATION.md) — host lifecycle and examples.
- [Runtime files](docs/RUNTIME_FILE_INVENTORY.md) — data layout and cleanup.
- [Historical design notes](docs/history/) — early Python comparison; not current specification.

Licensed under the [Zlib License](LICENSE).


