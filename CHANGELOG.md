# Changelog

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
