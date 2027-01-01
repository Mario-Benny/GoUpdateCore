# JSON Lines IPC v4 · GoUpdateCore 1.2.1

Run `serve --stdio` beside the core executable; the runtime root is always the executable's directory. Read stdout continuously. Each UTF-8 request ends with LF and fits in 1 MiB including LF. A nonempty request_id is limited to 128 bytes. Use unique identifiers without secrets. One example per line follows.

~~~json
{"protocol_version":4,"type":"request","request_id":"a","command":"check","params":{"current_version":"1.0","latest_version":"1.1"}}
{"protocol_version":4,"type":"request","request_id":"b","command":"heartbeat"}
{"protocol_version":4,"type":"request","request_id":"c","command":"shutdown"}
~~~

The ready event contains ready, engine_name (GoUpdateCore), engine_version (1.2.1), protocol_version (4), config_schema (5), log_schema (1), commands, capabilities and auto_check on success. A failed startup always reports ready=false with a structured `error` object (`code`, `category`, `retryable`, `http_status`, `message`) and exits with code 2; the legacy `reason` string is no longer emitted. Each frame carries increasing seq and protocol_version. Route by type before request_id because events can share the originating ID. Responses carry success and result or a structured [error](ERROR_CODES.md).

## Protocol and configuration errors

A request whose `protocol_version` is missing or not `4` receives `ProtocolMismatch` (category `protocol`) with an additional integer `supported_protocol_version` field. Malformed JSON/UTF-8 frames, malformed request fields (`type`, `request_id`), unknown commands and invalid task parameters receive `ValueError`. Configuration failures during startup or task loading use dedicated codes: `ConfigNotInitialized`, `ConfigMissing`, `ConfigInvalidJSON`, `ConfigInvalid`, `ConfigSchemaMismatch` and `ConfigReadFailed` (all category `config`). There is no automatic protocol downgrade or legacy compatibility layer.

## Admission

Under the server mutex, at most one active `check` and one active `download` may run at a time. A second concurrent request of the same command is rejected with `Busy`; `check` and `download` may overlap, and `clean` is serialized by the cross-process download lock. Tasks are admitted before their goroutine starts, and `startGate` ensures the `accepted` response is written before any task event can overtake it.

| Command | Parameters and result |
| --- | --- |
| get_version | Structured identity: engine_name, engine_version, protocol_version, config_schema, log_schema, platform and arch |
| heartbeat | Reset the configured heartbeat watchdog and return alive |
| check, download | [Task fields](CONFIGURATION.md). Receive accepted and task_id before task events. |
| get_status | Current state and a map of tasks including up to 100 terminal records. A persisted running state observed with no lock owner is reported as interrupted. This is a snapshot, not an instruction to resume. |
| cancel | task_id. running becomes cancelling until work stops. Finished tasks keep their outcome. |
| clean | Optional all and dry_run booleans. Returns paths and bytes. |
| shutdown | Stop admission, cancel active work, wait for workers and return shutdown_completed, reason, cancelled IDs, retained paths, resumable directories and cleaned paths. |

Events include ready, auto_check_started, version_check_result, auto_download_started, auto_download_skipped, download_connections, download_downgraded, retry, progress, task_finished and shutdown on host loss if writable. Progress is throttled around 150 ms. data contains stage, downloaded_bytes, total_bytes, bytes_per_second, eta_seconds, requested_connections, actual_connections, attempt and an optional downgrade_reason. Unknown measurements may be null or absent. A task ends once as completed, failed or cancelled. A completed check can report check_failed in its result. Link automatic downloads via trigger_check_task_id.

A completed download returns an absolute path under the executable's download directory, size, status, calculated sha256, expected_sha256 when supplied, expected_hash_present, expected_hash_matched, requested_threads, actual_threads and optional downgrade_reason and resume_reset_reason. The verification object has size, sha256 and manifest_signature fields. Size is passed. SHA-256 and manifest signature are passed when verified and skipped when not used. A verification failure returns a failed task. Optional warnings contain cache_cleanup_failed, state_update_failed or state_cleanup_failed after delivery. The task remains completed. resource includes hash_source, signature_verified and optional trusted_key_id. Check release metadata includes release_name, release_tag, release_url, published_at, release_notes, notes_format, notes_verified and notes_truncated. Treat release notes as untrusted text.

The v4 task parameters omit destination and all directory overrides. A filename must be a single safe basename. Use init to generate schema 5 configuration next to the executable.

Send heartbeat more frequently than host.heartbeat_seconds when enabled. Optional `--host-pid` explicitly identifies the monitored process. EOF, input failure, stalled or broken stdout, heartbeat expiry and observed process exit trigger cancellation. On Windows, `hostGone` distinguishes `hostAlive`, `hostExited` and `hostUnknown`; only a confirmed exit terminates IPC. Recovery and completed files are preserved. Shutdown inventories reflect observed files and bounded history. Delivery cannot be guaranteed after a broken pipe. CLI does not use this watchdog.

A retained Range checkpoint can generate a `DOWNLOAD_PAUSED` text LOG record. This does not create another IPC terminal event. Wait for task_finished and check the shutdown summary if the channel remains open.
