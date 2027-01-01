# Changelog

## 1.2.1

- Unified IPC `ready` failures as structured `error` objects and added `ProtocolMismatch` with `supported_protocol_version`. Invalid JSON, request fields, task parameters and configuration failures have distinct stable error codes.
- Added classified configuration errors, `version --json`, and shared structured identity fields for CLI and IPC `get_version`.
- Hardened downloads: delivered-orphan cache cleanup gated by `cleanup.clear_temp_on_success`, batched stream disk checks, secure no-follow part-file opening, digest validation for pre-resolved resources, and special-purpose IP filtering with a local-proxy-safe design.
- Structured log redaction keeps URL schemes, safe host names and diagnostic fields while hiding credentials, cookies, userinfo and signed-URL secrets, including quoted values and values containing spaces, pipes or escaped characters.
- Hardened internal state against polluted responses: response headers are capped at 64 KiB, ETag and Content-Range values are length- and format-validated and never echoed into state or errors, and serialized state writes are limited to 1 MiB. Oversized or corrupt `state.json` is quarantined and rebuilt; invalid `resume.json` is discarded as a cache; `clean` and downloads recover automatically. Configuration files are never auto-recovered.
- File safety: part files are verified on the opened no-follow handle before truncation (no `O_TRUNC`/`CREATE_ALWAYS`), and bounded state reads use a read-only, handle-validated opener. Windows reserved device names are rejected during resource-name validation. Delivered-cache cleanup requires a verified recorded SHA-256.
- Documented when configuration changes take effect. Configuration Schema 5, JSON Lines IPC v4 and LOG Schema 1 are unchanged.

## 1.2.0

- Fixed all runtime paths beside the executable. Downloads are delivered only to `download/`.
- Switched to config schema 5 and IPC v4. Removed destination overrides and placed manifest public keys in userdata.
- Download results include verification outcomes and post-delivery cleanup warnings.
- Publish verified files with atomic no-overwrite moves on Windows, Linux and macOS. Removed the publisher copy and enabled macOS exclusive rename in CGO-free builds using `golang.org/x/sys`.
- Retained text LOG schema 1 and added regression coverage for the fixed download tree.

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
