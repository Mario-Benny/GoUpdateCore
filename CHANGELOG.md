# Changelog

## 1.1.0

### Breaking changes

- Hosts must use [JSON Lines IPC v3](docs/IPC_PROTOCOL.md). The ready event advertises capabilities and schema versions. Responses and events carry sequence numbers and structured errors.
- Both configuration files now use [schema 3](docs/CONFIGURATION.md). Initialize a fresh data root and transfer reviewed settings manually. Version 2 files are not imported.
- Download filenames no longer require a specific extension. Path and filename safety checks still apply.

### Updates

- Added configurable heartbeat and host process monitoring. Host loss cancels active work and preserves eligible Range data for a later retry.
- Added [CSV diagnostics](docs/LOGGING_SPEC.md) with task and session identifiers, rotation, a global storage budget and loss reporting.
- Expanded version comparison to numeric and date-based versions, variable segment counts and Alpha, Beta and RC suffixes. Checks can return release notes without a separate request.
- Added optional SHA-256 sidecar discovery for direct URLs, Content-Disposition filenames, disk space checks and SOCKS5 proxy support.
- Added [build scripts](docs/BUILD.md) for Windows, Linux and macOS on amd64 and arm64. Windows amd64 passed native tests. The other five targets have [cross-build validation](docs/PLATFORMS.md) only.

## 1.0.0

GoUpdateCore is a standalone Windows amd64 update and download core.

- Version checks from manual values, local or remote JSON/TXT files, and GitHub Release tags, with SemVer ordering including prereleases.
- Configurable automatic check and automatic download at startup; the host always decides what happens after download.
- Concurrent HTTP Range downloads with ETag-based resume, single-connection fallback for unknown-length streams, retry with backoff, and full-file SHA-256 verification.
- Optional Ed25519 verification of signed manifests and SHA-256 sidecars from GitHub Release assets.
- JSON Lines IPC service with asynchronous tasks, progress events, cancellation, bounded task history, and one active download per data root.
- CLI commands: `version`, `init`, `validate`, `check`, `download`, `clean`, and `serve --stdio`.
- Windows cross-process locking, corrupt-state quarantine, and cache cleanup with dry-run support.
- Zero third-party Go modules and a single self-contained executable.
